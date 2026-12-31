package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/xilistudios/lele/pkg/channels"
	"github.com/xilistudios/lele/pkg/config"
)

var subagentTaskIDPattern = regexp.MustCompile(`^subagent-\d+$`)

func agentSubcommand(args []string) (string, []string, bool) {
	if len(args) == 0 {
		return "", nil, false
	}
	switch args[0] {
	case "list", "stop", "feedback", "ask":
		return args[0], args[1:], true
	}
	return "", nil, false
}

type controlArgs struct {
	positionals []string
	json        bool
	turn        bool
	message     string
	hasMessage  bool
	session     string
}

func parseControlArgs(name string, args []string, allowed ...string) (controlArgs, error) {
	allow := make(map[string]bool, len(allowed))
	for _, flag := range allowed {
		allow[flag] = true
	}

	var parsed controlArgs
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			parsed.positionals = append(parsed.positionals, args[i+1:]...)
			break
		}
		if arg == "--json" && allow["json"] {
			parsed.json = true
			continue
		}
		if arg == "--turn" && allow["turn"] {
			parsed.turn = true
			continue
		}
		if allow["session"] {
			value, matched, err := controlFlagValue(arg, args, &i, "--session", "-s")
			if matched {
				if err != nil {
					return controlArgs{}, fmt.Errorf("lele agent %s: %w", name, err)
				}
				parsed.session = value
				continue
			}
		}
		if allow["message"] {
			value, matched, err := controlFlagValue(arg, args, &i, "--message", "-m")
			if matched {
				if err != nil {
					return controlArgs{}, fmt.Errorf("lele agent %s: %w", name, err)
				}
				parsed.message = value
				parsed.hasMessage = true
				continue
			}
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			return controlArgs{}, fmt.Errorf("unknown flag %q for lele agent %s", arg, name)
		}
		parsed.positionals = append(parsed.positionals, arg)
	}
	return parsed, nil
}

func controlFlagValue(arg string, args []string, i *int, long, short string) (string, bool, error) {
	switch {
	case arg == long || arg == short:
		if *i+1 >= len(args) {
			return "", true, fmt.Errorf("%s requires a value", arg)
		}
		*i++
		return args[*i], true, nil
	case strings.HasPrefix(arg, long+"="):
		return strings.TrimPrefix(arg, long+"="), true, nil
	case strings.HasPrefix(arg, short+"="):
		return strings.TrimPrefix(arg, short+"="), true, nil
	}
	return "", false, nil
}

func agentControlMain(name string, args []string, globalSession string, out, stderr io.Writer) int {
	if err := runAgentControl(name, args, globalSession, out); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return 1
	}
	return 0
}

func runAgentControl(name string, args []string, globalSession string, out io.Writer) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	return runAgentSubcommand(cfg, name, args, globalSession, out)
}

func runAgentSubcommand(cfg *config.Config, name string, args []string, globalSession string, out io.Writer) error {
	switch name {
	case "list":
		return runAgentList(cfg, args, out)
	case "stop":
		return runAgentStop(cfg, args, globalSession, out)
	case "feedback":
		return runAgentFeedback(cfg, args, globalSession, out)
	case "ask":
		return runAgentAsk(cfg, args, globalSession, out)
	}
	return fmt.Errorf("unknown agent subcommand %q", name)
}

func runAgentList(cfg *config.Config, args []string, out io.Writer) error {
	return runAgentListWithClock(cfg, args, out, time.Now)
}

func runAgentListWithClock(cfg *config.Config, args []string, out io.Writer, now func() time.Time) error {
	parsed, err := parseControlArgs("list", args, "json")
	if err != nil {
		return err
	}
	if len(parsed.positionals) > 0 {
		return fmt.Errorf("lele agent list takes no positional arguments")
	}

	client, err := newGatewayClient(cfg)
	if err != nil {
		return err
	}
	resp, err := client.listActive()
	if err != nil {
		return err
	}
	if parsed.json {
		data, err := json.MarshalIndent(resp, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(data))
		return nil
	}
	writeActiveSessions(out, resp.Sessions, now())
	return nil
}

func writeActiveSessions(out io.Writer, sessions []channels.ActiveSessionInfo, now time.Time) {
	if len(sessions) == 0 {
		fmt.Fprintln(out, "No active agent sessions.")
		return
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SESSION\tAGENT\tMODEL\tSTATE\tUPDATED")
	for _, session := range sessions {
		state := "idle"
		if session.Processing {
			state = "processing"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n",
			session.SessionKey,
			displayValue(session.AgentID),
			displayValue(session.Model),
			state,
			formatRelativeAge(session.Updated, now),
		)
		for _, task := range session.Subagents {
			if task.Label == "" {
				fmt.Fprintf(tw, "  %s\t%s\n", task.TaskID, task.Status)
				continue
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\n", task.TaskID, task.Status, task.Label)
		}
	}
	tw.Flush()
}

func displayValue(value string) string {
	if strings.TrimSpace(value) == "" {
		return "-"
	}
	return value
}

func formatRelativeAge(updated, now time.Time) string {
	if updated.IsZero() {
		return "never"
	}
	elapsed := now.Sub(updated)
	if elapsed < 0 {
		elapsed = 0
	}
	switch {
	case elapsed < time.Minute:
		return "just now"
	case elapsed < time.Hour:
		return fmt.Sprintf("%dm ago", int(elapsed.Minutes()))
	case elapsed < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(elapsed.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(elapsed.Hours()/24))
	}
}

func subagentQualifier(target, local, global string) string {
	qualifier := strings.TrimSpace(local)
	if qualifier != "" || !subagentTaskIDPattern.MatchString(target) {
		return qualifier
	}
	return strings.TrimSpace(global)
}

func runAgentStop(cfg *config.Config, args []string, globalSession string, out io.Writer) error {
	usage := errors.New("usage: lele agent stop [-s <session>] <session|task-id> [--turn]")
	parsed, err := parseControlArgs("stop", args, "turn", "session")
	if err != nil {
		return err
	}
	if len(parsed.positionals) != 1 {
		return usage
	}
	target := parsed.positionals[0]
	qualifier := subagentQualifier(target, parsed.session, globalSession)

	client, err := newGatewayClient(cfg)
	if err != nil {
		return err
	}
	if subagentTaskIDPattern.MatchString(target) {
		resolved, err := resolveSubagentTarget(client, target, qualifier)
		if err != nil {
			return err
		}
		if _, err := client.stopSubagent(resolved.sessionKey, resolved.taskID); err != nil {
			return err
		}
		fmt.Fprintf(out, "Stopped subagent %s.\n", resolved.taskID)
		return nil
	}
	if qualifier != "" {
		return fmt.Errorf("lele agent stop: -s <session> only qualifies a subagent task id")
	}

	scope := "session"
	if parsed.turn {
		scope = "turn"
	}
	resp, err := client.stopSession(target, scope)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, formatStopSessionResult(resp, target, scope))
	return nil
}

// formatStopSessionResult keeps `agent stop` honest (A2): when the
// gateway reports cancelled=false, the session had no active turn, so
// say so instead of echoing a success string. Gateways that do not
// report the flag (older builds) keep the legacy passthrough.
func formatStopSessionResult(resp channels.SessionStopResponse, target, scope string) string {
	if resp.Cancelled != nil && !*resp.Cancelled {
		if scope == "turn" {
			return fmt.Sprintf("No active turn to interrupt for %s.", target)
		}
		return fmt.Sprintf("No active turn to stop for %s.", target)
	}
	return resp.Result
}

func runAgentFeedback(cfg *config.Config, args []string, globalSession string, out io.Writer) error {
	usage := errors.New("usage: lele agent feedback [-s <session>] <session|task-id> <message>")
	parsed, err := parseControlArgs("feedback", args, "message", "session")
	if err != nil {
		return err
	}
	if len(parsed.positionals) == 0 {
		return usage
	}
	target := parsed.positionals[0]
	qualifier := subagentQualifier(target, parsed.session, globalSession)
	message := parsed.message
	if !parsed.hasMessage {
		message = strings.Join(parsed.positionals[1:], " ")
	}
	message = strings.TrimSpace(message)
	if message == "" {
		return usage
	}

	client, err := newGatewayClient(cfg)
	if err != nil {
		return err
	}
	if subagentTaskIDPattern.MatchString(target) {
		resolved, err := resolveSubagentTarget(client, target, qualifier)
		if err != nil {
			return err
		}
		resp, err := client.subagentFeedback(resolved.sessionKey, resolved.taskID, message)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Feedback %s for %s.\n", resp.Delivery, resolved.taskID)
		return nil
	}
	if qualifier != "" {
		return fmt.Errorf("lele agent feedback: -s <session> only qualifies a subagent task id")
	}

	resp, err := client.sessionFeedback(target, message)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Feedback %s for %s.\n", resp.Delivery, target)
	return nil
}

func runAgentAsk(cfg *config.Config, args []string, globalSession string, out io.Writer) error {
	sessionKey, question, err := parseAgentAskArgs(args, globalSession)
	if err != nil {
		return err
	}
	client, err := newGatewayClient(cfg)
	if err != nil {
		return err
	}
	resp, err := client.askSession(sessionKey, question)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, resp.Answer)
	return nil
}

func parseAgentAskArgs(args []string, globalSession string) (string, string, error) {
	usage := errors.New("usage: lele agent ask [-s <session>] <question>")
	parsed, err := parseControlArgs("ask", args, "session", "message")
	if err != nil {
		return "", "", err
	}
	sessionKey := strings.TrimSpace(parsed.session)
	if sessionKey == "" {
		sessionKey = strings.TrimSpace(globalSession)
	}
	if sessionKey == "" {
		sessionKey = defaultCLISession
	}
	question := parsed.message
	if !parsed.hasMessage {
		question = strings.Join(parsed.positionals, " ")
	}
	question = strings.TrimSpace(question)
	if question == "" {
		return "", "", usage
	}
	return sessionKey, question, nil
}

type subagentTarget struct {
	taskID     string
	sessionKey string
}

func resolveSubagentTarget(client *gatewayClient, taskID, sessionQualifier string) (subagentTarget, error) {
	if sessionQualifier != "" {
		return subagentTarget{taskID: taskID, sessionKey: sessionQualifier}, nil
	}

	resp, err := client.listActive()
	if err != nil {
		return subagentTarget{}, err
	}

	var candidates []string
	seen := make(map[string]bool)
	for _, session := range resp.Sessions {
		if seen[session.SessionKey] {
			continue
		}
		for _, task := range session.Subagents {
			if task.TaskID != taskID {
				continue
			}
			seen[session.SessionKey] = true
			candidates = append(candidates, session.SessionKey)
			break
		}
	}

	switch len(candidates) {
	case 0:
		return subagentTarget{}, fmt.Errorf("subagent task %s not found among active sessions", taskID)
	case 1:
		return subagentTarget{taskID: taskID, sessionKey: candidates[0]}, nil
	default:
		sort.Strings(candidates)
		return subagentTarget{}, fmt.Errorf("subagent task %s is active in multiple sessions (%s); qualify the target with -s <session>",
			taskID, strings.Join(candidates, ", "))
	}
}
