package mcp

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
)

type rawToolSchemas struct {
	mu     sync.Mutex
	schema map[string]json.RawMessage
}

func newRawToolSchemas() *rawToolSchemas {
	return &rawToolSchemas{schema: make(map[string]json.RawMessage)}
}

func (r *rawToolSchemas) recordPage(result json.RawMessage) {
	var page struct {
		Tools []struct {
			Name        string          `json:"name"`
			InputSchema json.RawMessage `json:"inputSchema"`
		} `json:"tools"`
	}
	if len(result) == 0 || json.Unmarshal(result, &page) != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, tool := range page.Tools {
		if tool.Name == "" || len(tool.InputSchema) == 0 {
			continue
		}
		r.schema[tool.Name] = append(json.RawMessage(nil), tool.InputSchema...)
	}
}

func (r *rawToolSchemas) byName() map[string]json.RawMessage {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.schema) == 0 {
		return nil
	}
	out := make(map[string]json.RawMessage, len(r.schema))
	for name, raw := range r.schema {
		out[name] = raw
	}
	return out
}

type schemaCapturingTransport struct {
	transport.Interface
	schemas *rawToolSchemas
}

func (t *schemaCapturingTransport) SendRequest(ctx context.Context, req transport.JSONRPCRequest) (*transport.JSONRPCResponse, error) {
	resp, err := t.Interface.SendRequest(ctx, req)
	if err == nil && resp != nil && req.Method == string(mcp.MethodToolsList) {
		t.schemas.recordPage(resp.Result)
	}
	return resp, err
}

func (t *schemaCapturingTransport) SetRequestHandler(handler transport.RequestHandler) {
	if bidirectional, ok := t.Interface.(transport.BidirectionalInterface); ok {
		bidirectional.SetRequestHandler(handler)
	}
}

func (t *schemaCapturingTransport) SetProtocolVersion(version string) {
	if httpConn, ok := t.Interface.(transport.HTTPConnection); ok {
		httpConn.SetProtocolVersion(version)
	}
}
