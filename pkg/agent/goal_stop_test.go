package agent

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/providers"
)

type gatedContinueGoalJudge struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (j *gatedContinueGoalJudge) JudgeGoal(context.Context, string, string, string) (bool, string, error) {
	gate := false
	j.once.Do(func() {
		gate = true
		close(j.entered)
	})
	if gate {
		<-j.release
	}
	return false, "CONTINUE: keep working", nil
}

type slowStopGoalProvider struct {
	delay time.Duration
}

func (p *slowStopGoalProvider) Chat(ctx context.Context, _ []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]interface{}) (*providers.LLMResponse, error) {
	select {
	case <-time.After(p.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return &providers.LLMResponse{Content: "still working", ToolCalls: []providers.ToolCall{}}, nil
}

func (p *slowStopGoalProvider) GetDefaultModel() string { return "slow-stop-goal-model" }

func newGoalStopTestLoop(t *testing.T) (*AgentLoop, *llmRunnerImpl, *AgentInstance, *GoalManager) {
	t.Helper()
	tmpDir := t.TempDir()
	t.Setenv("LELE_CONFIG_DIR", tmpDir)

	cfg := &config.Config{Agents: config.AgentsConfig{Defaults: config.AgentDefaults{
		Workspace:         tmpDir,
		Model:             "test-model",
		MaxTokens:         4096,
		MaxToolIterations: 10,
		Provider:          "test-provider",
	}}}

	al := NewAgentLoop(cfg, bus.NewMessageBus())
	t.Cleanup(al.Stop)

	gm := NewGoalManager(filepath.Join(tmpDir, "goals"))
	al.goalManager = gm

	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.Provider = &slowStopGoalProvider{delay: 5 * time.Millisecond}

	return al, newLLMRunner(al), agent, gm
}

func waitForGoalLoopActive(t *testing.T, al *AgentLoop, sessionKey string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if al.isGoalLoopActive(sessionKey) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("goal loop never became active")
}

func TestStopCommandStopsGoalLoop(t *testing.T) {
	al, runner, agent, gm := newGoalStopTestLoop(t)
	const sessionKey = "test-session"

	judge := &gatedContinueGoalJudge{entered: make(chan struct{}), release: make(chan struct{})}
	gm.SetJudge(judge)
	gm.Set(sessionKey, "Ship the fix", 1000000)

	done := make(chan struct{})
	go func() {
		defer close(done)
		runner.maybeRunGoalContinuation(agent, processOptions{
			SessionKey: sessionKey,
			Channel:    "native",
			ChatID:     "chat-1",
		}, "working on it")
	}()

	select {
	case <-judge.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("goal loop never reached the judge")
	}
	waitForGoalLoopActive(t, al, sessionKey)

	if _, handled := al.commandHandler.handleCommand(context.Background(), bus.InboundMessage{
		Channel:    "native",
		SenderID:   "tui",
		ChatID:     "chat-1",
		Content:    "/stop",
		SessionKey: sessionKey,
	}); !handled {
		t.Fatal("/stop was not handled")
	}

	close(judge.release)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("/stop did not stop the goal loop")
	}

	goal := gm.Get(sessionKey)
	if goal == nil {
		t.Fatal("goal disappeared after /stop")
	}
	if goal.Status != GoalPaused {
		t.Fatalf("goal status after /stop = %q, want %q", goal.Status, GoalPaused)
	}
	if al.isGoalLoopActive(sessionKey) {
		t.Fatal("goal loop still marked active after /stop")
	}

	turns := gm.Get(sessionKey).TurnsUsed
	time.Sleep(100 * time.Millisecond)
	if got := gm.Get(sessionKey).TurnsUsed; got != turns {
		t.Fatalf("goal loop kept advancing after /stop: turns %d -> %d", turns, got)
	}
}
func TestStopGoalLoopPausesActiveGoalWithoutRunningLoop(t *testing.T) {
	al, _, _, gm := newGoalStopTestLoop(t)
	const sessionKey = "test-session-idle"

	gm.Set(sessionKey, "Ship the fix", 10)

	if stopped, paused := al.stopGoalLoop(sessionKey); !stopped || !paused {
		t.Fatal("stopGoalLoop reported nothing to stop for an active goal")
	}
	if goal := gm.Get(sessionKey); goal == nil || goal.Status != GoalPaused {
		t.Fatalf("goal status = %+v, want paused", goal)
	}
	if stopped, paused := al.stopGoalLoop(sessionKey); stopped || paused {
		t.Fatal("stopGoalLoop reported a stop for an already paused goal with no running loop")
	}
}

type gatedDoneGoalJudge struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (j *gatedDoneGoalJudge) JudgeGoal(context.Context, string, string, string) (bool, string, error) {
	j.once.Do(func() { close(j.entered) })
	<-j.release
	return true, "DONE", nil
}

func TestStopDuringGoalJudgeDiscardsDoneVerdict(t *testing.T) {
	al, runner, agent, gm := newGoalStopTestLoop(t)
	const sessionKey = "test-session-late-done"

	judge := &gatedDoneGoalJudge{entered: make(chan struct{}), release: make(chan struct{})}
	gm.SetJudge(judge)
	gm.Set(sessionKey, "Ship the fix", 10)

	done := make(chan struct{})
	go func() {
		defer close(done)
		runner.maybeRunGoalContinuation(agent, processOptions{
			SessionKey: sessionKey,
			Channel:    "native",
			ChatID:     "chat-1",
		}, "working on it")
	}()

	select {
	case <-judge.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("goal loop never reached the judge")
	}
	waitForGoalLoopActive(t, al, sessionKey)

	if _, handled := al.commandHandler.handleCommand(context.Background(), bus.InboundMessage{
		Channel:    "native",
		SenderID:   "tui",
		ChatID:     "chat-1",
		Content:    "/stop",
		SessionKey: sessionKey,
	}); !handled {
		t.Fatal("/stop was not handled")
	}

	close(judge.release)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("/stop did not stop the goal loop")
	}

	outbound := drainOutbound(al.bus)
	if len(outbound) == 0 {
		t.Fatal("no outbound messages captured, the assertions below would be vacuous")
	}
	for _, msg := range outbound {
		if strings.Contains(msg.Content, "Goal achieved") {
			t.Fatalf("a DONE verdict that arrived after /stop was reported to the chat: %q", msg.Content)
		}
	}

	goal := gm.Get(sessionKey)
	if goal == nil {
		t.Fatal("goal disappeared after /stop")
	}
	if goal.Status != GoalPaused {
		t.Fatalf("goal status after a late DONE verdict = %q, want %q", goal.Status, GoalPaused)
	}
	if al.isGoalLoopActive(sessionKey) {
		t.Fatal("goal loop still marked active after /stop")
	}
}

type contextAwareGoalJudge struct {
	entered chan struct{}
	once    sync.Once
}

func (j *contextAwareGoalJudge) JudgeGoal(ctx context.Context, _ string, _ string, _ string) (bool, string, error) {
	j.once.Do(func() { close(j.entered) })
	<-ctx.Done()
	return false, "", ctx.Err()
}

func TestStopCommandCancelsTheGoalContext(t *testing.T) {
	al, runner, agent, gm := newGoalStopTestLoop(t)
	const sessionKey = "test-session-ctx-cancel"

	judge := &contextAwareGoalJudge{entered: make(chan struct{})}
	gm.SetJudge(judge)
	gm.Set(sessionKey, "Ship the fix", 10)

	done := make(chan struct{})
	go func() {
		defer close(done)
		runner.maybeRunGoalContinuation(agent, processOptions{
			SessionKey: sessionKey,
			Channel:    "native",
			ChatID:     "chat-1",
		}, "working on it")
	}()

	select {
	case <-judge.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("goal loop never reached the judge")
	}
	waitForGoalLoopActive(t, al, sessionKey)

	if _, handled := al.commandHandler.handleCommand(context.Background(), bus.InboundMessage{
		Channel:    "native",
		SenderID:   "tui",
		ChatID:     "chat-1",
		Content:    "/stop",
		SessionKey: sessionKey,
	}); !handled {
		t.Fatal("/stop was not handled")
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("/stop did not cancel the goal context: the judge is still blocked on ctx.Done()")
	}

	goal := gm.Get(sessionKey)
	if goal == nil {
		t.Fatal("goal disappeared after /stop")
	}
	if goal.Status != GoalPaused {
		t.Fatalf("goal status after /stop = %q, want %q", goal.Status, GoalPaused)
	}
	if al.isGoalLoopActive(sessionKey) {
		t.Fatal("goal loop still marked active after /stop")
	}
}
func TestStopCommandResponseMentionsThePausedGoal(t *testing.T) {
	al, _, _, gm := newGoalStopTestLoop(t)
	const sessionKey = "test-session-stop-text"
	gm.Set(sessionKey, "Ship the fix", 10)

	response, handled := al.commandHandler.handleCommand(context.Background(), bus.InboundMessage{
		Channel:    "native",
		SenderID:   "tui",
		ChatID:     "chat-1",
		Content:    "/stop",
		SessionKey: sessionKey,
	})
	if !handled {
		t.Fatal("/stop was not handled")
	}
	if !strings.Contains(response, "Objetivo pausado") || !strings.Contains(response, "/goal resume") {
		t.Fatalf("/stop paused the goal without saying so, response = %q", response)
	}
	if goal := gm.Get(sessionKey); goal == nil || goal.Status != GoalPaused {
		t.Fatalf("goal status after /stop = %+v, want paused", goal)
	}
}

func TestStopCommandResponseDoesNotClaimAPauseWithoutAGoal(t *testing.T) {
	al, _, _, _ := newGoalStopTestLoop(t)

	response, handled := al.commandHandler.handleCommand(context.Background(), bus.InboundMessage{
		Channel:    "native",
		SenderID:   "tui",
		ChatID:     "chat-1",
		Content:    "/stop",
		SessionKey: "test-session-stop-text-none",
	})
	if !handled {
		t.Fatal("/stop was not handled")
	}
	if strings.Contains(response, "Objetivo pausado") {
		t.Fatalf("/stop claimed a paused goal for a session without one, response = %q", response)
	}
}
