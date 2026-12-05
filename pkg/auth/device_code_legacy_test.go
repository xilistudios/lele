package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const legacyLoginDeadline = 10 * time.Second

type loginOutcome struct {
	cred *AuthCredential
	err  error
}

func awaitLoginDeviceCode(t *testing.T, cfg OAuthProviderConfig) loginOutcome {
	t.Helper()

	done := make(chan loginOutcome, 1)
	go func() {
		cred, err := LoginDeviceCode(cfg)
		done <- loginOutcome{cred: cred, err: err}
	}()

	select {
	case out := <-done:
		return out
	case <-time.After(legacyLoginDeadline):
		t.Fatalf("LoginDeviceCode() kept polling a terminal failure for %s", legacyLoginDeadline)
		return loginOutcome{}
	}
}

func pollServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestPollDeviceCodeTerminalErrors(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantPhrase string
	}{
		{
			name:       "expired token",
			status:     http.StatusBadRequest,
			body:       `{"error":"expired_token","error_description":"the device code has expired"}`,
			wantPhrase: "expired",
		},
		{
			name:       "access denied",
			status:     http.StatusForbidden,
			body:       `{"error":"access_denied","error_description":"the user denied the request"}`,
			wantPhrase: "denied",
		},
		{
			name:       "invalid client",
			status:     http.StatusUnauthorized,
			body:       `{"error":"invalid_client","error_description":"unknown client"}`,
			wantPhrase: "invalid_client",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := pollServer(t, tc.status, tc.body)
			cfg := OpenAIOAuthConfig()
			cfg.LegacyDeviceTokenURL = srv.URL

			cred, err := pollDeviceCode(cfg, "device-1", "user-1")
			if err == nil {
				t.Fatalf("pollDeviceCode() = %+v, want a terminal error", cred)
			}
			if cred != nil {
				t.Errorf("pollDeviceCode() = %+v, want nil credential", cred)
			}
			if errors.Is(err, errDeviceCodePending) {
				t.Fatalf("pollDeviceCode() error = %q, want it to be terminal, not pending", err)
			}
			if !strings.Contains(strings.ToLower(err.Error()), tc.wantPhrase) {
				t.Errorf("pollDeviceCode() error = %q, want it to mention %q", err, tc.wantPhrase)
			}
		})
	}
}

func TestPollDeviceCodeRetriesWhilePending(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "authorization pending", body: `{"error":"authorization_pending"}`},
		{name: "slow down", body: `{"error":"slow_down","error_description":"poll less often"}`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := pollServer(t, http.StatusBadRequest, tc.body)
			cfg := OpenAIOAuthConfig()
			cfg.LegacyDeviceTokenURL = srv.URL

			cred, err := pollDeviceCode(cfg, "device-1", "user-1")
			if cred != nil {
				t.Errorf("pollDeviceCode() = %+v, want nil credential", cred)
			}
			if !errors.Is(err, errDeviceCodePending) {
				t.Fatalf("pollDeviceCode() error = %v, want it to be retryable (pending)", err)
			}
		})
	}
}

func TestPollDeviceCodeRetriesOnNetworkError(t *testing.T) {
	srv := pollServer(t, http.StatusOK, `{}`)
	cfg := OpenAIOAuthConfig()
	cfg.LegacyDeviceTokenURL = srv.URL
	srv.Close()

	cred, err := pollDeviceCode(cfg, "device-1", "user-1")
	if cred != nil {
		t.Errorf("pollDeviceCode() = %+v, want nil credential", cred)
	}
	if !errors.Is(err, errDeviceCodePending) {
		t.Fatalf("pollDeviceCode() error = %v, want a transient error to be retried", err)
	}
}

func TestLoginDeviceCodeStopsOnTerminalPollError(t *testing.T) {
	s := newDeviceFlowServer(t)
	captureDeviceFlowOut(t)

	s.pollStatuses = []int{http.StatusBadRequest}
	s.pollBodies = []string{`{"error":"expired_token","error_description":"the device code has expired"}`}

	out := awaitLoginDeviceCode(t, s.openAIConfig(s.Client()))

	if out.err == nil {
		t.Fatalf("LoginDeviceCode() = %+v, want a terminal error", out.cred)
	}
	if !strings.Contains(out.err.Error(), "expired") {
		t.Errorf("LoginDeviceCode() error = %q, want it to mention the expired code", out.err)
	}

	_, _, _, _, pollHits, _, _, _, tokenHits, _, _, _ := s.snapshot()
	if pollHits != 1 {
		t.Errorf("poll endpoint hits = %d, want 1 (a terminal error must stop the loop)", pollHits)
	}
	if tokenHits != 0 {
		t.Errorf("token endpoint hits = %d, want 0", tokenHits)
	}
}

func TestLoginDeviceCodeKeepsPollingWhilePending(t *testing.T) {
	s := newDeviceFlowServer(t)
	captureDeviceFlowOut(t)

	s.pollStatuses = []int{http.StatusBadRequest, http.StatusBadRequest, http.StatusOK}
	s.pollBodies = []string{`{"error":"authorization_pending"}`, `{"error":"slow_down"}`, ""}

	out := awaitLoginDeviceCode(t, s.openAIConfig(s.Client()))

	if out.err != nil {
		t.Fatalf("LoginDeviceCode() error: %v", out.err)
	}
	if out.cred == nil || out.cred.AccessToken != "at-openai" {
		t.Fatalf("LoginDeviceCode() = %+v, want the exchanged credential", out.cred)
	}

	_, _, _, _, pollHits, _, _, _, tokenHits, _, _, _ := s.snapshot()
	if pollHits != 3 {
		t.Errorf("poll endpoint hits = %d, want 3 (pending answers must be retried)", pollHits)
	}
	if tokenHits != 1 {
		t.Errorf("token endpoint hits = %d, want 1", tokenHits)
	}
}

func TestLoginDeviceCodeStopsOnCodeExchangeFailure(t *testing.T) {
	s := newDeviceFlowServer(t)
	captureDeviceFlowOut(t)

	s.tokenStatus = http.StatusBadRequest
	s.tokenBody = `{"error":"invalid_grant","error_description":"code was already redeemed"}`

	out := awaitLoginDeviceCode(t, s.openAIConfig(s.Client()))

	if out.err == nil {
		t.Fatalf("LoginDeviceCode() = %+v, want the exchange failure", out.cred)
	}
	if !strings.Contains(out.err.Error(), "code was already redeemed") {
		t.Errorf("LoginDeviceCode() error = %q, want it to carry the exchange failure", out.err)
	}

	_, _, _, _, pollHits, _, _, _, tokenHits, _, _, _ := s.snapshot()
	if pollHits != 1 {
		t.Errorf("poll endpoint hits = %d, want 1 (an exchange failure must stop the loop)", pollHits)
	}
	if tokenHits != 1 {
		t.Errorf("token endpoint hits = %d, want 1", tokenHits)
	}
}
