package common

import (
	"net/http"
	"sync"
	"testing"
)

func TestNewStreamingHTTPClientSharesOneTransport(t *testing.T) {
	first := NewStreamingHTTPClient("")
	second := NewStreamingHTTPClient("")

	if first.Transport == nil || second.Transport == nil {
		t.Fatal("expected explicit transports")
	}
	if first.Transport != second.Transport {
		t.Fatalf("transports differ (%T): streaming clients must share one connection pool per proxy", first.Transport)
	}
}

func TestNewStreamingHTTPClientSharesOneTransportPerProxy(t *testing.T) {
	direct := NewStreamingHTTPClient("")
	proxied := NewStreamingHTTPClient("http://127.0.0.1:8080")
	proxiedAgain := NewStreamingHTTPClient("http://127.0.0.1:8080")

	if direct.Transport == proxied.Transport {
		t.Fatal("a proxied client must not share the transport of a direct one")
	}
	if proxied.Transport != proxiedAgain.Transport {
		t.Fatal("clients with the same proxy must share one transport")
	}
}

func TestNewHTTPClientSharesOneTransportPerProxy(t *testing.T) {
	first := NewHTTPClient("http://127.0.0.1:8080")
	second := NewHTTPClient("http://127.0.0.1:8080")

	if first.Transport == nil {
		t.Fatal("expected an explicit transport for a proxied client")
	}
	if first.Transport != second.Transport {
		t.Fatalf("transports differ (%T): clients with the same proxy must share one connection pool", first.Transport)
	}
}

func TestSharedTransportConcurrentLookup(t *testing.T) {
	const workers = 32

	var wg sync.WaitGroup
	transports := make([]http.RoundTripper, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			transports[idx] = NewStreamingHTTPClient("").Transport
		}(i)
	}
	wg.Wait()

	for i := 1; i < workers; i++ {
		if transports[i] != transports[0] {
			t.Fatalf("worker %d got a different transport (%T)", i, transports[i])
		}
	}
}
