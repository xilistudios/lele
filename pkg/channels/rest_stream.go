package channels

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/logger"
)

const (
	restStreamDeadline = 5 * time.Minute

	sseWriteTimeout = 30 * time.Second
)

type restStreamEvent struct {
	event string
	data  interface{}
}

type restStreamSubscriber struct {
	id         string
	clientID   string
	sessionKey string
	messageID  string
	ch         chan restStreamEvent
}

// registerRESTStreamSubscriber subscribes to one session's events and returns
// nil when the instance has already been stopped: the fan-out of a stopped
// channel never sees the subscriber, so the stream would hang until its
// deadline instead of failing fast with a 503.
func (n *NativeChannel) registerRESTStreamSubscriber(clientID, sessionKey, messageID string) *restStreamSubscriber {
	sub := &restStreamSubscriber{
		id:         uuid.New().String(),
		clientID:   clientID,
		sessionKey: sessionKey,
		messageID:  messageID,
		ch:         make(chan restStreamEvent, 512),
	}

	n.mu.Lock()
	defer n.mu.Unlock()

	if n.stopped {
		return nil
	}
	if n.restStreams == nil {
		n.restStreams = make(map[string]*restStreamSubscriber)
	}
	n.restStreams[sub.id] = sub
	return sub
}

func (n *NativeChannel) unregisterRESTStreamSubscriber(id string) {
	n.mu.Lock()
	defer n.mu.Unlock()

	sub, ok := n.restStreams[id]
	if !ok {
		return
	}
	delete(n.restStreams, id)
	close(sub.ch)
}

func (n *NativeChannel) emitNativeEvent(sessionKey, event string, data interface{}, messageID string) {
	n.sendWSEvent(sessionKey, event, data)
	n.fanoutRESTStream(sessionKey, event, data, messageID)
}

func (n *NativeChannel) fanoutRESTStream(sessionKey, event string, data interface{}, messageID string) {
	evt := restStreamEvent{event: event, data: data}
	terminal := restStreamTerminalEvents[event]

	n.mu.RLock()
	var overflowed []string
	for _, sub := range n.restStreams {
		if !sessionKeyMatches(sub.sessionKey, sessionKey) {
			continue
		}
		if sub.messageID != "" && messageID != "" && sub.messageID != messageID {
			continue
		}

		if enqueueRESTStreamEvent(sub, evt) || !terminal {
			continue
		}
		overflowed = append(overflowed, sub.id)
	}
	n.mu.RUnlock()

	for _, id := range overflowed {
		logger.WarnCF("native", "closing SSE stream that cannot keep up with terminal events", map[string]interface{}{
			"stream_id": id,
		})
		n.unregisterRESTStreamSubscriber(id)
	}
}

// restStreamTerminalEvents are the events that end or complete a turn. Losing
// one leaves the reader waiting for the stream deadline and reporting a timeout
// although the turn finished, so they are never dropped silently.
var restStreamTerminalEvents = map[string]bool{
	"message.complete": true,
	"history.updated":  true,
	"error":            true,
	"cancel.ack":       true,
}

// enqueueRESTStreamEvent hands an event to a subscriber without blocking the
// dispatcher. Stream chunks are dropped when the subscriber is behind: the
// buffer stays bounded and the next chunk carries the following content. A
// terminal event evicts the oldest buffered chunk to make room instead.
func enqueueRESTStreamEvent(sub *restStreamSubscriber, evt restStreamEvent) bool {
	select {
	case sub.ch <- evt:
		return true
	default:
	}

	if !restStreamTerminalEvents[evt.event] {
		return false
	}

	select {
	case <-sub.ch:
	default:
		return false
	}

	select {
	case sub.ch <- evt:
		return true
	default:
		return false
	}
}

func writeSSE(w http.ResponseWriter, event string, data interface{}) error {
	payload, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return sseGuardedWrite(w, []byte(fmt.Sprintf("event: %s\ndata: %s\n\n", event, payload)))
}

func sseGuardedWrite(w http.ResponseWriter, data []byte) error {
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	_, err := w.Write(data)
	return err
}

func (n *NativeChannel) handleChatSendStream(w http.ResponseWriter, r *http.Request) {
	var req ChatSendRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "body_invalid")
		return
	}

	if !hasSendablePayload(req.Content, req.Attachments) {
		writeError(w, http.StatusBadRequest, "message content or an attachment is required", "content_missing")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming is not supported", "stream_unavailable")
		return
	}

	clientID := getClientID(r)
	sessionKey := req.SessionKey
	if sessionKey == "" {
		sessionKey = clientID
	}

	if !n.validateSessionOwnership(clientID, sessionKey) {
		writeError(w, http.StatusForbidden, "access denied to this session", "session_forbidden")
		return
	}

	n.auth.TrackSessionKey(clientID, sessionKey)

	if req.AgentID != "" {
		n.agentLoop.HintSessionAgent(sessionKey, req.AgentID)
	}

	messageID := uuid.New().String()

	ackSessionKey := sessionKey
	if n.agentLoop != nil {
		ackSessionKey = n.agentLoop.ResolveSessionKey(sessionKey)
	}

	sub := n.registerRESTStreamSubscriber(clientID, ackSessionKey, messageID)
	if sub == nil {
		writeError(w, http.StatusServiceUnavailable, "native channel is not available", "channel_unavailable")
		return
	}
	defer n.unregisterRESTStreamSubscriber(sub.id)

	attachments := n.processAttachments(req.Attachments, sessionKey)

	if !hasSendablePayload(req.Content, attachments) {
		writeError(w, http.StatusBadRequest, "attachments could not be read; add text or re-upload", "attachments_rejected")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
		logger.DebugCF("native", "chat stream: could not clear write deadline", map[string]interface{}{"error": err})
	}

	if err := writeSSE(w, "message.ack", ChatSendResponse{
		MessageID:  messageID,
		SessionKey: ackSessionKey,
	}); err != nil {
		return
	}
	flusher.Flush()

	msg := bus.InboundMessage{
		Channel:     ChannelName,
		SenderID:    clientID,
		ChatID:      sessionKey,
		Content:     req.Content,
		Attachments: attachments,
		SessionKey:  sessionKey,
		Metadata:    map[string]string{"message_id": messageID},
	}
	n.base.publishInbound(&msg)

	deadline := time.After(restStreamDeadline)
	completeSeen := false
	historySeen := false

	streamDone := func() bool {
		return completeSeen && historySeen
	}

	for {
		select {
		case evt, ok := <-sub.ch:
			if !ok {
				return
			}
			if err := writeSSE(w, evt.event, evt.data); err != nil {
				return
			}
			flusher.Flush()

			switch evt.event {
			case "message.complete":
				completeSeen = true
			case "history.updated":
				historySeen = true
			case "error", "cancel.ack":
				return
			}

			if streamDone() {
				return
			}

		case <-deadline:
			logger.WarnCF("native", "SSE stream deadline reached; closing connection", map[string]interface{}{
				"session_key":   sessionKey,
				"message_id":    messageID,
				"complete_seen": completeSeen,
				"history_seen":  historySeen,
			})
			writeSSE(w, "error", map[string]interface{}{
				"message_id":  messageID,
				"session_key": sessionKey,
				"error":       "stream timeout",
				"error_code":  "stream_timeout",
			})
			flusher.Flush()
			return

		case <-r.Context().Done():
			return
		}
	}
}

func (n *NativeChannel) handleStreamStatus(w http.ResponseWriter, r *http.Request) {
	sessionKey := r.PathValue("sessionKey")
	if sessionKey == "" {
		writeError(w, http.StatusBadRequest, "session key is required", "session_key_missing")
		return
	}

	clientID := getClientID(r)
	if !n.validateSessionOwnership(clientID, sessionKey) {
		writeError(w, http.StatusForbidden, "access denied to this session", "session_forbidden")
		return
	}

	if n.agentLoop == nil {
		writeError(w, http.StatusServiceUnavailable, "agent loop not available", "agent_unavailable")
		return
	}

	inProgress := n.agentLoop.GetInProgressAssistant(sessionKey)
	var streams []map[string]interface{}
	if inProgress != nil {
		streams = append(streams, map[string]interface{}{
			"message_id":        "",
			"session_key":       sessionKey,
			"content":           inProgress.Content,
			"reasoning_content": inProgress.ReasoningContent,
			"done":              false,
		})
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"streams": streams,
	})
}

func (n *NativeChannel) handleStreamState(w http.ResponseWriter, r *http.Request) {
	sessionKey := r.PathValue("sessionKey")
	messageID := r.PathValue("messageID")
	if sessionKey == "" || messageID == "" {
		writeError(w, http.StatusBadRequest, "session key and message ID are required", "params_missing")
		return
	}

	clientID := getClientID(r)
	if !n.validateSessionOwnership(clientID, sessionKey) {
		writeError(w, http.StatusForbidden, "access denied to this session", "session_forbidden")
		return
	}

	if n.agentLoop == nil {
		writeError(w, http.StatusServiceUnavailable, "agent loop not available", "agent_unavailable")
		return
	}

	inProgress := n.agentLoop.GetInProgressAssistant(sessionKey)
	if inProgress == nil {
		writeError(w, http.StatusNotFound, "no in-progress stream found", "stream_not_found")
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"message_id":        "",
		"session_key":       sessionKey,
		"content":           inProgress.Content,
		"reasoning_content": inProgress.ReasoningContent,
		"done":              false,
	})
}
