package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const oauthHangDeadline = 5 * time.Second

func withOAuthRequestTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	previous := oauthRequestTimeout
	oauthRequestTimeout = d
	t.Cleanup(func() { oauthRequestTimeout = previous })
}

func hangingTokenServer(t *testing.T) *httptest.Server {
	t.Helper()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	return srv
}

type refreshOutcome struct {
	cred *AuthCredential
	err  error
	took time.Duration
}

func awaitRefresh(t *testing.T, call func() (*AuthCredential, error)) refreshOutcome {
	t.Helper()
	done := make(chan refreshOutcome, 1)
	go func() {
		start := time.Now()
		cred, err := call()
		done <- refreshOutcome{cred: cred, err: err, took: time.Since(start)}
	}()
	select {
	case out := <-done:
		return out
	case <-time.After(oauthHangDeadline):
		t.Fatalf("refresh against a stalled token endpoint did not return within %s", oauthHangDeadline)
		return refreshOutcome{}
	}
}

func TestOAuthHTTPClientIsBoundedWhenConfigHasNone(t *testing.T) {
	cfg := GeminiOAuthConfig()
	if cfg.HTTPClient != nil {
		t.Fatalf("precondition: GeminiOAuthConfig().HTTPClient = %v, want nil", cfg.HTTPClient)
	}

	client := oauthHTTPClient(cfg)
	if client == http.DefaultClient {
		t.Fatal("oauthHTTPClient() fell back to http.DefaultClient, which has no timeout")
	}
	if client.Timeout <= 0 {
		t.Fatalf("oauthHTTPClient() timeout = %s, want a positive timeout", client.Timeout)
	}
}

func TestEnsureFreshCredentialRefreshHangTimesOutAndReleasesLock(t *testing.T) {
	setupRefreshTestStore(t)
	withOAuthRequestTimeout(t, 300*time.Millisecond)

	hang := hangingTokenServer(t)

	if err := SetCredential("gemini", expiredCred("gemini", "rt-1")); err != nil {
		t.Fatalf("SetCredential() error: %v", err)
	}

	cfg := GeminiOAuthConfig()
	cfg.TokenURL = hang.URL

	out := awaitRefresh(t, func() (*AuthCredential, error) {
		return EnsureFreshCredential("gemini", cfg, RefreshPolicy{RequireOAuthMethod: true})
	})

	if out.err == nil {
		t.Fatalf("EnsureFreshCredential() error = nil (cred=%+v), want a timeout error", out.cred)
	}
	if out.cred != nil {
		t.Errorf("EnsureFreshCredential() = %+v, want nil credential", out.cred)
	}
	if !strings.Contains(out.err.Error(), "refreshing token") {
		t.Errorf("EnsureFreshCredential() error = %q, want it to name the token refresh", out.err)
	}

	acquired := make(chan struct{})
	go func() {
		l := refreshLockFor("gemini")
		l.Lock()
		close(acquired)
		l.Unlock()
	}()
	select {
	case <-acquired:
	case <-time.After(2 * time.Second):
		t.Fatal("per-provider refresh lock is still held after the stalled refresh failed")
	}
}

func TestRefreshAccessTokenHangTimesOut(t *testing.T) {
	withOAuthRequestTimeout(t, 300*time.Millisecond)

	hang := hangingTokenServer(t)
	cfg := GeminiOAuthConfig()
	cfg.TokenURL = hang.URL

	out := awaitRefresh(t, func() (*AuthCredential, error) {
		return RefreshAccessToken(expiredCred("gemini", "rt-1"), cfg)
	})

	if out.err == nil {
		t.Fatalf("RefreshAccessToken() error = nil (cred=%+v), want a timeout error", out.cred)
	}
}
