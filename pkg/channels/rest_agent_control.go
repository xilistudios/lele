package channels

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

const maxSubagentTaskIDLen = 64

type ChatActiveResponse struct {
	Sessions []ActiveSessionInfo `json:"sessions"`
}

type SessionStopRequest struct {
	Scope string `json:"scope"`
}

type SessionStopResponse struct {
	Result string `json:"result"`
}

type SessionFeedbackRequest struct {
	Content string `json:"content"`
}

type FeedbackResponse struct {
	Delivery string `json:"delivery"`
}

type SessionAskRequest struct {
	Question string `json:"question"`
}

type SessionAskResponse struct {
	Answer     string `json:"answer"`
	SessionKey string `json:"session_key"`
}

type SubagentStopResponse struct {
	Stopped bool `json:"stopped"`
}

func (n *NativeChannel) handleChatActive(w http.ResponseWriter, r *http.Request) {
	clientID := getClientID(r)
	if n.agentLoop == nil {
		writeJSON(w, http.StatusOK, ChatActiveResponse{Sessions: []ActiveSessionInfo{}})
		return
	}

	active := n.agentLoop.ActiveSessions()
	sessions := make([]ActiveSessionInfo, 0, len(active))
	for _, entry := range active {
		if !n.validateSessionOwnership(clientID, entry.SessionKey) {
			continue
		}
		sessions = append(sessions, entry)
	}

	writeJSON(w, http.StatusOK, ChatActiveResponse{Sessions: sessions})
}

func (n *NativeChannel) handleSessionStop(w http.ResponseWriter, r *http.Request) {
	sessionKey := r.PathValue("sessionKey")
	clientID := getClientID(r)

	if !n.validateSessionOwnership(clientID, sessionKey) {
		writeError(w, http.StatusForbidden, "access denied to this session", "session_forbidden")
		return
	}

	var req SessionStopRequest
	if err := decodeOptionalJSONBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "body_invalid")
		return
	}

	scope := strings.TrimSpace(req.Scope)
	if scope == "" {
		scope = CancelScopeSession
	}
	if scope != CancelScopeSession && scope != CancelScopeTurn {
		writeError(w, http.StatusBadRequest, "invalid cancel scope: "+scope, "scope_invalid")
		return
	}

	var result string
	if scope == CancelScopeTurn {
		result = n.agentLoop.InterruptAgent(sessionKey)
	} else {
		result = n.agentLoop.StopAgent(sessionKey)
	}

	n.emitNativeEvent(sessionKey, "cancel.ack", map[string]interface{}{
		"status":      "cancelled",
		"session_key": sessionKey,
		"scope":       scope,
	}, "")

	writeJSON(w, http.StatusOK, SessionStopResponse{Result: result})
}

func (n *NativeChannel) handleSessionFeedback(w http.ResponseWriter, r *http.Request) {
	sessionKey := r.PathValue("sessionKey")
	clientID := getClientID(r)

	if !n.validateSessionOwnership(clientID, sessionKey) {
		writeError(w, http.StatusForbidden, "access denied to this session", "session_forbidden")
		return
	}

	var req SessionFeedbackRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "body_invalid")
		return
	}

	content := strings.TrimSpace(req.Content)
	if content == "" {
		writeError(w, http.StatusBadRequest, "feedback content is required", "content_missing")
		return
	}

	delivery, err := n.agentLoop.SendSessionFeedback(sessionKey, content)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "feedback_failed")
		return
	}

	writeJSON(w, http.StatusOK, FeedbackResponse{Delivery: delivery})
}

func (n *NativeChannel) handleSessionAsk(w http.ResponseWriter, r *http.Request) {
	sessionKey := r.PathValue("sessionKey")
	clientID := getClientID(r)

	if !n.validateSessionOwnership(clientID, sessionKey) {
		writeError(w, http.StatusForbidden, "access denied to this session", "session_forbidden")
		return
	}

	var req SessionAskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "body_invalid")
		return
	}

	question := strings.TrimSpace(req.Question)
	if question == "" {
		writeError(w, http.StatusBadRequest, "question is required", "question_missing")
		return
	}

	answer, err := n.agentLoop.AskAboutSession(r.Context(), sessionKey, question)
	if err != nil {
		if strings.Contains(err.Error(), "not found or has no history") {
			writeError(w, http.StatusNotFound, err.Error(), "session_not_found")
			return
		}
		writeError(w, http.StatusBadGateway, err.Error(), "ask_failed")
		return
	}

	writeJSON(w, http.StatusOK, SessionAskResponse{Answer: answer, SessionKey: sessionKey})
}

func (n *NativeChannel) handleSubagentStop(w http.ResponseWriter, r *http.Request) {
	sessionKey := r.PathValue("sessionKey")
	taskID := r.PathValue("taskID")
	clientID := getClientID(r)

	if rejectInvalidSubagentTaskID(w, taskID) {
		return
	}

	if !n.validateSessionOwnership(clientID, sessionKey) {
		writeError(w, http.StatusForbidden, "access denied to this session", "session_forbidden")
		return
	}

	if !n.agentLoop.StopSubagentTask(sessionKey, taskID) {
		writeError(w, http.StatusNotFound, "subagent task not found: "+taskID, "subagent_not_found")
		return
	}

	writeJSON(w, http.StatusOK, SubagentStopResponse{Stopped: true})
}

func (n *NativeChannel) handleSubagentFeedback(w http.ResponseWriter, r *http.Request) {
	sessionKey := r.PathValue("sessionKey")
	taskID := r.PathValue("taskID")
	clientID := getClientID(r)

	if rejectInvalidSubagentTaskID(w, taskID) {
		return
	}

	if !n.validateSessionOwnership(clientID, sessionKey) {
		writeError(w, http.StatusForbidden, "access denied to this session", "session_forbidden")
		return
	}

	var req SessionFeedbackRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "body_invalid")
		return
	}

	content := strings.TrimSpace(req.Content)
	if content == "" {
		writeError(w, http.StatusBadRequest, "feedback content is required", "content_missing")
		return
	}

	delivery, err := n.agentLoop.SendSubagentFeedback(r.Context(), sessionKey, taskID, content)
	if err != nil {
		message := err.Error()
		switch {
		case strings.Contains(message, "not found"):
			writeError(w, http.StatusNotFound, message, "subagent_not_found")
		case strings.Contains(message, "is not active"):
			writeError(w, http.StatusConflict, message, "subagent_not_active")
		default:
			writeError(w, http.StatusInternalServerError, message, "feedback_failed")
		}
		return
	}

	writeJSON(w, http.StatusOK, FeedbackResponse{Delivery: delivery})
}

func rejectInvalidSubagentTaskID(w http.ResponseWriter, taskID string) bool {
	if len(taskID) > maxSubagentTaskIDLen {
		writeError(w, http.StatusBadRequest, "subagent id too long", "subagent_id_invalid")
		return true
	}
	if !subagentIDRegex.MatchString(taskID) {
		writeError(w, http.StatusBadRequest, "invalid subagent id format", "subagent_id_invalid")
		return true
	}
	return false
}

func decodeOptionalJSONBody(r *http.Request, target interface{}) error {
	if err := json.NewDecoder(r.Body).Decode(target); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}
