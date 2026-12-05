package openai_compat

import (
	"net/http"
	"testing"
)

func TestProviderInstancesShareOneTransport(t *testing.T) {
	first := NewProviderWithOptions("k", "https://example.invalid/v1", "", Options{})
	second := NewProviderWithOptions("k", "https://example.invalid/v1", "", Options{})

	if first.httpClient.Transport == nil || second.httpClient.Transport == nil {
		t.Fatal("precondition: expected explicit transports")
	}
	if first.httpClient.Transport != second.httpClient.Transport {
		t.Fatalf("transports differ (%T): every provider for the same proxy must share one connection pool", first.httpClient.Transport)
	}
}

func TestProviderInstancesShareOneTransportPerProxy(t *testing.T) {
	direct := NewProviderWithOptions("k", "https://example.invalid/v1", "", Options{})
	directAgain := NewProviderWithOptions("k2", "https://other.invalid/v1", "", Options{})
	proxied := NewProviderWithOptions("k", "https://example.invalid/v1", "http://127.0.0.1:8080", Options{})

	if direct.httpClient.Transport != directAgain.httpClient.Transport {
		t.Fatal("providers on different api bases with the same (empty) proxy must share one transport")
	}
	if proxied.httpClient.Transport == direct.httpClient.Transport {
		t.Fatal("a proxied provider must not share the transport of a direct one")
	}

	transport, ok := proxied.httpClient.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("proxied transport = %T, want *http.Transport", proxied.httpClient.Transport)
	}
	req, err := http.NewRequest(http.MethodGet, "https://example.invalid/v1/chat/completions", nil)
	if err != nil {
		t.Fatalf("NewRequest() error = %v", err)
	}
	proxyURL, err := transport.Proxy(req)
	if err != nil {
		t.Fatalf("Proxy() error = %v", err)
	}
	if proxyURL == nil || proxyURL.String() != "http://127.0.0.1:8080" {
		t.Fatalf("proxy = %v, want http://127.0.0.1:8080", proxyURL)
	}
}
