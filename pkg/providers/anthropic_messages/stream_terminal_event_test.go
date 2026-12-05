package anthropicmessages

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/xilistudios/lele/pkg/providers/common"
)

func TestParseAnthropicSSEStreamRejectsCleanEOFBeforeMessageStop(t *testing.T) {
	body := joinSSEEvents(
		sseEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":10,"output_tokens":1}}}`),
		sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
		sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"The answer is 42, and the explana"}}`),
	)

	doneCalled := false
	resp, err := parseAnthropicSSEStream(context.Background(), strings.NewReader(body), func(chunk string, done bool) {
		if done {
			doneCalled = true
		}
	}, nil)

	if err == nil {
		t.Fatalf("parseAnthropicSSEStream() error = nil, want an error for a stream cut before message_stop (finish=%q)", resp.FinishReason)
	}
	if !errors.Is(err, common.ErrStreamTruncated) {
		t.Fatalf("error = %v, want it to wrap common.ErrStreamTruncated", err)
	}
	if resp == nil {
		t.Fatal("expected the partial response alongside the error")
	}
	if resp.Content != "The answer is 42, and the explana" {
		t.Errorf("partial content = %q, want the received delta text", resp.Content)
	}
	if doneCalled {
		t.Fatal("onChunk(\"\", true) must not be called for a truncated stream")
	}
}

func TestParseAnthropicSSEStreamKeepsToolCallOnCleanEOF(t *testing.T) {
	body := joinSSEEvents(
		sseEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":10,"output_tokens":1}}}`),
		sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"write_file"}}`),
		sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"a.txt\",\"content\":\"hello\"}"}}`),
	)

	resp, err := parseAnthropicSSEStream(context.Background(), strings.NewReader(body), func(string, bool) {}, nil)

	if !errors.Is(err, common.ErrStreamTruncated) {
		t.Fatalf("error = %v, want it to wrap common.ErrStreamTruncated", err)
	}
	if resp == nil {
		t.Fatal("expected the partial response alongside the error")
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("toolCalls = %d, want the fully received tool call kept", len(resp.ToolCalls))
	}
	tc := resp.ToolCalls[0]
	if tc.ID != "toolu_1" || tc.Name != "write_file" {
		t.Errorf("tool call = %+v, want id toolu_1 / name write_file", tc)
	}
	if tc.Arguments["path"] != "a.txt" || tc.Arguments["content"] != "hello" {
		t.Errorf("arguments = %v, want the received JSON arguments", tc.Arguments)
	}
	if !tc.ArgumentsTruncated {
		t.Error("ArgumentsTruncated = false, want true for a tool call whose content_block_stop never arrived")
	}
}

func TestParseAnthropicSSEStreamDropsUnsentToolCallOnCleanEOF(t *testing.T) {
	body := joinSSEEvents(
		sseEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":10,"output_tokens":1}}}`),
		sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"write_file"}}`),
	)

	resp, err := parseAnthropicSSEStream(context.Background(), strings.NewReader(body), func(string, bool) {}, nil)

	if !errors.Is(err, common.ErrStreamTruncated) {
		t.Fatalf("error = %v, want it to wrap common.ErrStreamTruncated", err)
	}
	if len(resp.ToolCalls) != 0 {
		t.Fatalf("toolCalls = %d, want none for a tool_use block that carried no arguments", len(resp.ToolCalls))
	}
}

func TestParseAnthropicSSEStreamAcceptsStopReasonWithoutMessageStop(t *testing.T) {
	body := joinSSEEvents(
		sseEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":10,"output_tokens":1}}}`),
		sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
		sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`),
		sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`),
		sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`),
	)

	doneCalled := false
	resp, err := parseAnthropicSSEStream(context.Background(), strings.NewReader(body), func(chunk string, done bool) {
		if done {
			doneCalled = true
		}
	}, nil)

	if err != nil {
		t.Fatalf("parseAnthropicSSEStream() error = %v, want nil for a stream that ends on message_delta with a stop_reason", err)
	}
	if resp.Content != "hi" {
		t.Errorf("Content = %q, want the received delta text", resp.Content)
	}
	if resp.FinishReason != "stop" {
		t.Errorf("FinishReason = %q, want %q", resp.FinishReason, "stop")
	}
	if !doneCalled {
		t.Fatal("onChunk(\"\", true) must be called for a complete stream")
	}
}

func TestParseAnthropicSSEStreamRejectsMessageDeltaWithoutStopReason(t *testing.T) {
	body := joinSSEEvents(
		sseEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":10,"output_tokens":1}}}`),
		sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
		sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"The answer is 42"}}`),
		sseEvent("message_delta", `{"type":"message_delta","delta":{},"usage":{"output_tokens":2}}`),
	)

	doneCalled := false
	resp, err := parseAnthropicSSEStream(context.Background(), strings.NewReader(body), func(chunk string, done bool) {
		if done {
			doneCalled = true
		}
	}, nil)

	if !errors.Is(err, common.ErrStreamTruncated) {
		t.Fatalf("error = %v, want it to wrap common.ErrStreamTruncated", err)
	}
	if resp == nil {
		t.Fatal("expected the partial response alongside the error")
	}
	if resp.Content != "The answer is 42" {
		t.Errorf("partial content = %q, want the received delta text", resp.Content)
	}
	if doneCalled {
		t.Fatal("onChunk(\"\", true) must not be called for a truncated stream")
	}
}

func TestParseAnthropicSSEStreamAcceptsMessageStop(t *testing.T) {
	body := joinSSEEvents(
		sseEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":10,"output_tokens":1}}}`),
		sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
		sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`),
		sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`),
		sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`),
		sseEvent("message_stop", `{"type":"message_stop"}`),
	)

	doneCalled := false
	resp, err := parseAnthropicSSEStream(context.Background(), strings.NewReader(body), func(chunk string, done bool) {
		if done {
			doneCalled = true
		}
	}, nil)

	if err != nil {
		t.Fatalf("parseAnthropicSSEStream() error = %v, want nil", err)
	}
	if resp.FinishReason != "stop" {
		t.Errorf("FinishReason = %q, want %q", resp.FinishReason, "stop")
	}
	if !doneCalled {
		t.Fatal("onChunk(\"\", true) must be called on a complete stream")
	}
}
