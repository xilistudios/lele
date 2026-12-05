package openai_compat

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/xilistudios/lele/pkg/providers/common"
)

func TestParseSSEStreamRejectsCleanEOFBeforeTerminalEvent(t *testing.T) {
	body := "data: {\"choices\":[{\"delta\":{\"content\":\"The answer is 4\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"2, and the explana\"}}]}\n\n"

	doneCalled := false
	resp, err := parseSSEStream(context.Background(), strings.NewReader(body), func(chunk string, done bool) {
		if done {
			doneCalled = true
		}
	}, nil)

	if err == nil {
		t.Fatalf("parseSSEStream() error = nil, want an error for a stream cut before finish_reason/[DONE] (finish=%q)", resp.FinishReason)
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

func TestParseSSEStreamRejectsCleanEOFBeforeAnyChunk(t *testing.T) {
	_, err := parseSSEStream(context.Background(), strings.NewReader(""), func(string, bool) {}, nil)
	if !errors.Is(err, common.ErrStreamTruncated) {
		t.Fatalf("error = %v, want it to wrap common.ErrStreamTruncated", err)
	}
}

func TestParseSSEStreamAcceptsFinishReasonWithoutDone(t *testing.T) {
	body := "data: {\"choices\":[{\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\n"

	doneCalled := false
	resp, err := parseSSEStream(context.Background(), strings.NewReader(body), func(chunk string, done bool) {
		if done {
			doneCalled = true
		}
	}, nil)

	if err != nil {
		t.Fatalf("parseSSEStream() error = %v, want nil when the finish_reason was received", err)
	}
	if resp.FinishReason != "stop" {
		t.Errorf("FinishReason = %q, want %q", resp.FinishReason, "stop")
	}
	if !doneCalled {
		t.Fatal("onChunk(\"\", true) must be called on a complete stream")
	}
}

func TestParseSSEStreamAcceptsDoneWithoutFinishReason(t *testing.T) {
	body := "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n"

	resp, err := parseSSEStream(context.Background(), strings.NewReader(body), func(string, bool) {}, nil)
	if err != nil {
		t.Fatalf("parseSSEStream() error = %v, want nil for a [DONE] terminated stream", err)
	}
	if resp.Content != "hi" {
		t.Errorf("Content = %q, want %q", resp.Content, "hi")
	}
}
