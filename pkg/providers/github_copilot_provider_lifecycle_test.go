package providers

import "testing"

func TestNewGitHubCopilotProviderDoesNotConnectAtConstruction(t *testing.T) {
	provider, err := NewGitHubCopilotProvider("127.0.0.1:1", "grpc", "gpt-4.1")
	if err != nil {
		t.Fatalf("NewGitHubCopilotProvider() error = %v, want nil: the CLI connection is lazy, at most one per provider instance", err)
	}
	if provider == nil {
		t.Fatal("NewGitHubCopilotProvider() returned a nil provider")
	}
	t.Cleanup(provider.Close)
}
