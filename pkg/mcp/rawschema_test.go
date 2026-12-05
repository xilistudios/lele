package mcp

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

const unionToolSchema = `{
  "type": "object",
  "oneOf": [
    {"$ref": "#/$defs/byQuery"},
    {"$ref": "#/$defs/byDocument"}
  ],
  "$defs": {
    "byQuery": {"type": "object", "properties": {"query": {"type": "string"}}, "required": ["query"]},
    "byDocument": {"type": "object", "properties": {"document_id": {"type": "string"}}, "required": ["document_id"]}
  },
  "properties": {
    "mode": {"enum": ["fast", "deep"], "default": "fast"},
    "if": true
  },
  "additionalProperties": false
}`

func inProcessDialer(t *testing.T, srv *server.MCPServer) *mcpDialer {
	t.Helper()
	d := &mcpDialer{timeout: 0, newClient: func(tr transport.Interface) mcpClient { return newMCPDialer().newClient(tr) }}
	d.factory = transportFactory{
		http: func(string, map[string]string) (transport.Interface, error) {
			return transport.NewInProcessTransport(srv), nil
		},
	}
	return d
}

func TestLoadServerPreservesTheFullToolSchema(t *testing.T) {
	srv := server.NewMCPServer("schemas", "1.0.0")
	srv.AddTool(mcp.Tool{
		Name:           "search",
		Description:    "Search either by query or by document id",
		RawInputSchema: json.RawMessage(unionToolSchema),
	}, func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{}, nil
	})

	paths := mcpFixture(t, `{"mcpServers": {"srv": {"url": "http://inproc.test/mcp", "type": "http"}}}`)
	d := inProcessDialer(t, srv)
	mgr := NewManager(paths, d)
	t.Cleanup(func() { _ = mgr.Close() })

	specs, err := mgr.LoadServer(context.Background(), "srv")
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	if len(specs) != 1 {
		t.Fatalf("specs = %+v, want one tool", specs)
	}

	var want map[string]interface{}
	if err := json.Unmarshal([]byte(unionToolSchema), &want); err != nil {
		t.Fatalf("unmarshal the source schema: %v", err)
	}
	if got := specs[0].InputSchema; !reflect.DeepEqual(got, want) {
		gotJSON, _ := json.Marshal(got)
		wantJSON, _ := json.Marshal(want)
		t.Fatalf("schema handed to the LLM lost keywords:\n got: %s\nwant: %s", gotJSON, wantJSON)
	}
	for _, key := range []string{"oneOf", "$defs", "properties", "additionalProperties"} {
		if _, ok := specs[0].InputSchema[key]; !ok {
			t.Errorf("top-level %q is missing from the schema", key)
		}
	}
}

func TestLoadServerSchemaFollowsToolRenames(t *testing.T) {
	srv := server.NewMCPServer("schemas", "1.0.0")
	srv.AddTool(mcp.Tool{Name: "plain", Description: "no raw schema"}, func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{}, nil
	})
	srv.AddTool(mcp.Tool{
		Name:           "unioned",
		Description:    "raw schema",
		RawInputSchema: json.RawMessage(`{"type":"object","anyOf":[{"required":["a"]},{"required":["b"]}]}`),
	}, func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{}, nil
	})

	paths := mcpFixture(t, `{"mcpServers": {"srv": {"url": "http://inproc.test/mcp", "type": "http"}}}`)
	mgr := NewManager(paths, inProcessDialer(t, srv))
	t.Cleanup(func() { _ = mgr.Close() })

	specs, err := mgr.LoadServer(context.Background(), "srv")
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	byRemote := make(map[string]map[string]interface{}, len(specs))
	for _, spec := range specs {
		byRemote[spec.RemoteName] = spec.InputSchema
	}
	if _, ok := byRemote["unioned"]["anyOf"]; !ok {
		t.Errorf("anyOf lost for %q: %v", "unioned", byRemote["unioned"])
	}
	if byRemote["plain"]["type"] != "object" {
		t.Errorf("the schema of a tool without a raw capture = %v, want the typed fallback", byRemote["plain"])
	}
}

func TestRawToolSchemasRecordPages(t *testing.T) {
	schemas := newRawToolSchemas()
	schemas.recordPage(json.RawMessage(`{"tools":[{"name":"a","inputSchema":{"type":"object","enum":["x"]}}]}`))
	schemas.recordPage(json.RawMessage(`{"tools":[{"name":"b","inputSchema":{"type":"object","oneOf":[{"required":["y"]}]}}]}`))
	schemas.recordPage(json.RawMessage(`{"tools":[{"name":"c"}]}`))
	schemas.recordPage(json.RawMessage(`not json`))

	got := schemas.byName()
	if len(got) != 2 {
		t.Fatalf("recorded schemas = %v, want a and b", got)
	}
	var a map[string]interface{}
	if err := json.Unmarshal(got["a"], &a); err != nil || a["enum"] == nil {
		t.Errorf("schema a = %s, want the enum kept", got["a"])
	}
	if _, ok := got["c"]; ok {
		t.Errorf("a tool without an inputSchema must not be recorded: %s", got["c"])
	}

	var empty *rawToolSchemas
	if empty.byName() != nil {
		t.Error("an absent recorder must read as no schemas")
	}
}

func TestSchemaCapturingTransportForwardsToTheDelegate(t *testing.T) {
	delegate := &forwardingTransport{}
	captured := &schemaCapturingTransport{Interface: delegate, schemas: newRawToolSchemas()}

	resp, err := captured.SendRequest(context.Background(), transport.JSONRPCRequest{Method: string(mcp.MethodToolsList)})
	if err != nil || resp == nil {
		t.Fatalf("SendRequest = (%v, %v)", resp, err)
	}
	if len(captured.schemas.byName()) != 1 {
		t.Errorf("tools/list response was not captured: %v", captured.schemas.byName())
	}

	captured.SetRequestHandler(func(context.Context, transport.JSONRPCRequest) (*transport.JSONRPCResponse, error) {
		return nil, nil
	})
	if !delegate.gotRequestHandler {
		t.Error("SetRequestHandler was not forwarded to a bidirectional delegate")
	}
	captured.SetProtocolVersion(mcp.LATEST_PROTOCOL_VERSION)
	if delegate.protocolVersion != mcp.LATEST_PROTOCOL_VERSION {
		t.Errorf("protocol version = %q, want it forwarded", delegate.protocolVersion)
	}

	plain := &schemaCapturingTransport{Interface: fakeTransport{}, schemas: newRawToolSchemas()}
	plain.SetRequestHandler(func(context.Context, transport.JSONRPCRequest) (*transport.JSONRPCResponse, error) {
		return nil, nil
	})
	plain.SetProtocolVersion("2024-11-05")
	if got := plain.schemas.byName(); got != nil {
		t.Errorf("a transport that never listed tools recorded %v", got)
	}
}

type forwardingTransport struct {
	gotRequestHandler bool
	protocolVersion   string
}

func (f *forwardingTransport) Start(context.Context) error { return nil }

func (f *forwardingTransport) SendRequest(context.Context, transport.JSONRPCRequest) (*transport.JSONRPCResponse, error) {
	return &transport.JSONRPCResponse{
		JSONRPC: "2.0",
		Result:  json.RawMessage(`{"tools":[{"name":"a","inputSchema":{"type":"object","oneOf":[{"required":["q"]}]}}]}`),
	}, nil
}

func (f *forwardingTransport) SendNotification(context.Context, mcp.JSONRPCNotification) error {
	return nil
}

func (f *forwardingTransport) SetNotificationHandler(func(mcp.JSONRPCNotification)) {}

func (f *forwardingTransport) Close() error { return nil }

func (f *forwardingTransport) GetSessionId() string { return "" }

func (f *forwardingTransport) SetRequestHandler(transport.RequestHandler) { f.gotRequestHandler = true }

func (f *forwardingTransport) SetProtocolVersion(version string) { f.protocolVersion = version }
