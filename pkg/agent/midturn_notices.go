package agent

import (
	"strings"
	"sync"

	"github.com/xilistudios/lele/pkg/notices"
)

const (
	midTurnNoticeSender    = "subagent"
	midTurnFeedbackSender  = "feedback"
	midTurnNoticeSeparator = "\n\n"
)

var midTurnNoticePrefix = notices.SystemNotice(midTurnNoticeSender, "")

type midTurnNotice struct {
	sender  string
	content string
	taskID  string
}

func (n midTurnNotice) messageContent() string {
	return notices.SystemNotice(n.sender, n.content)
}

func midTurnNoticesContent(items []midTurnNotice) string {
	if len(items) == 0 {
		return ""
	}

	sender := items[0].sender
	uniform := true
	for _, n := range items[1:] {
		if n.sender != sender {
			uniform = false
			break
		}
	}

	if uniform {
		bodies := make([]string, 0, len(items))
		for _, n := range items {
			bodies = append(bodies, n.content)
		}
		return notices.SystemNotice(sender, strings.Join(bodies, midTurnNoticeSeparator))
	}

	parts := make([]string, 0, len(items))
	for _, n := range items {
		parts = append(parts, n.messageContent())
	}
	return strings.Join(parts, midTurnNoticeSeparator)
}

type midTurnNoticeQueue struct {
	mu      sync.Mutex
	active  bool
	items   []midTurnNotice
	backlog []midTurnNotice
}

func (al *AgentLoop) midTurnNoticeQueueFor(sessionKey string) *midTurnNoticeQueue {
	if al == nil || sessionKey == "" {
		return nil
	}
	key := al.ResolveSessionKey(sessionKey)
	if key == "" {
		return nil
	}
	if q, ok := al.midTurnNotices.Load(key); ok {
		if queue, ok := q.(*midTurnNoticeQueue); ok {
			return queue
		}
	}
	queue := &midTurnNoticeQueue{}
	actual, _ := al.midTurnNotices.LoadOrStore(key, queue)
	if existing, ok := actual.(*midTurnNoticeQueue); ok {
		return existing
	}
	return queue
}

func (al *AgentLoop) activateMidTurnNotices(sessionKey string) *midTurnNoticeQueue {
	queue := al.midTurnNoticeQueueFor(sessionKey)
	if queue == nil {
		return nil
	}
	queue.mu.Lock()
	queue.active = true
	queue.items = append(queue.backlog, queue.items...)
	queue.backlog = nil
	queue.mu.Unlock()
	return queue
}

func (al *AgentLoop) retainMidTurnNotice(sessionKey string, notice midTurnNotice) {
	queue := al.midTurnNoticeQueueFor(sessionKey)
	if queue == nil || notice.content == "" {
		return
	}
	queue.mu.Lock()
	defer queue.mu.Unlock()
	queue.backlog = append(queue.backlog, notice)
}

func (al *AgentLoop) enqueueMidTurnNotice(sessionKey, content, taskID string) bool {
	return al.enqueueMidTurn(sessionKey, midTurnNotice{
		sender:  midTurnNoticeSender,
		content: content,
		taskID:  taskID,
	})
}

func (al *AgentLoop) enqueueMidTurnFeedback(sessionKey, content string) bool {
	return al.enqueueMidTurn(sessionKey, midTurnNotice{
		sender:  midTurnFeedbackSender,
		content: content,
	})
}

func (al *AgentLoop) enqueueMidTurn(sessionKey string, notice midTurnNotice) bool {
	queue := al.midTurnNoticeQueueFor(sessionKey)
	if queue == nil || notice.content == "" {
		return false
	}
	queue.mu.Lock()
	defer queue.mu.Unlock()
	if !queue.active {
		return false
	}
	queue.items = append(queue.items, notice)
	return true
}

func (q *midTurnNoticeQueue) drain() []midTurnNotice {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	items := q.items
	q.items = nil
	return items
}

func (q *midTurnNoticeQueue) drainOrDeactivate() []midTurnNotice {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) > 0 {
		items := q.items
		q.items = nil
		return items
	}
	q.active = false
	return nil
}

func (q *midTurnNoticeQueue) deactivate() []midTurnNotice {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.active = false
	items := q.items
	q.items = nil
	return items
}
