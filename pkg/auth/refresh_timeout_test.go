package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func unboundedClientConfig(t *testing.T) OAuthProviderConfig {
	t.Helper()
	withOAuthRequestTimeout(t, 300*time.Millisecond)

	cfg := GeminiOAuthConfig()
	cfg.HTTPClient = &http.Client{}
	return cfg
}

type refreshOutcome struct {
	cred *AuthCredential
	err  error
	took time.Duration
}

func awaitTokenCall(t *testing.T, what string, call func() (*AuthCredential, error)) refreshOutcome {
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
		t.Fatalf("%s against a stalled token endpoint did not return within %s", what, oauthHangDeadline)
		return refreshOutcome{}
	}
}

func awaitRefresh(t *testing.T, call func() (*AuthCredential, error)) refreshOutcome {
	t.Helper()
	return awaitTokenCall(t, "refresh", call)
}

func requireTimedOutWith(t *testing.T, out refreshOutcome, what, phrase string) {
	t.Helper()
	if out.err == nil {
		t.Fatalf("%s: error = nil (cred=%+v), want a timeout error", what, out.cred)
	}
	if out.cred != nil {
		t.Errorf("%s: credential = %+v, want nil", what, out.cred)
	}
	if !strings.Contains(out.err.Error(), phrase) {
		t.Errorf("%s: error = %q, want it to contain %q", what, out.err, phrase)
	}
	if out.took > oauthHangDeadline {
		t.Errorf("%s: took %s, want at most %s", what, out.took, oauthHangDeadline)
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

func TestRefreshAccessTokenHangIsBoundedWithUnboundedClient(t *testing.T) {
	hang := hangingTokenServer(t)
	cfg := unboundedClientConfig(t)
	cfg.TokenURL = hang.URL

	out := awaitTokenCall(t, "refresh with a client that has no timeout", func() (*AuthCredential, error) {
		return RefreshAccessToken(expiredCred("gemini", "rt-1"), cfg)
	})

	requireTimedOutWith(t, out, "refresh with a client that has no timeout", "refreshing token")
}

func TestExchangeCodeHangIsBoundedWithUnboundedClient(t *testing.T) {
	hang := hangingTokenServer(t)
	cfg := unboundedClientConfig(t)
	cfg.TokenURL = hang.URL

	out := awaitTokenCall(t, "code exchange with a client that has no timeout", func() (*AuthCredential, error) {
		return exchangeCodeForTokens(cfg, "code-1", "verifier-1", "http://127.0.0.1:1455/auth/callback")
	})

	requireTimedOutWith(t, out, "code exchange with a client that has no timeout", "exchanging code for tokens")
}

func TestPollDeviceCodeHangIsBoundedWithUnboundedClient(t *testing.T) {
	hang := hangingTokenServer(t)
	cfg := unboundedClientConfig(t)
	cfg.LegacyDeviceTokenURL = hang.URL

	out := awaitTokenCall(t, "device token poll with a client that has no timeout", func() (*AuthCredential, error) {
		return pollDeviceCode(cfg, "auth-id-1", "user-code-1")
	})

	requireTimedOutWith(t, out, "device token poll with a client that has no timeout", "")
	if !errors.Is(out.err, errDeviceCodePending) {
		t.Errorf("pollDeviceCode() error = %q, want it to wrap %v", out.err, errDeviceCodePending)
	}
}

func TestRFC8628PollHangIsBoundedWithUnboundedClient(t *testing.T) {
	hang := hangingTokenServer(t)
	cfg := unboundedClientConfig(t)

	params := url.Values{
		"client_id":   {cfg.ClientID},
		"device_code": {"device-code-1"},
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
	}

	out := awaitTokenCall(t, "RFC 8628 device token poll with a client that has no timeout", func() (*AuthCredential, error) {
		cred, _, err := rfc8628Poll(context.Background(), cfg, hang.URL, params, time.Second, "gemini")
		return cred, err
	})

	requireTimedOutWith(t, out, "RFC 8628 device token poll with a client that has no timeout", "polling device code token")
}
