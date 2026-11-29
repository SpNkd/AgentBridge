package security

import (
	"strings"
	"testing"
)

func TestRedactSecrets(t *testing.T) {
	input := "Using AWS AKIAIOSFODNN7EXAMPLE, GitHub ghp_1234567890abcdef1234567890, OpenAI sk-proj-abcdefghijklmnopqrstuvwx, password=supersecretvalue123"
	out, count := RedactSecrets(input)
	if count < 4 {
		t.Fatalf("expected at least 4 redactions, got %d (%s)", count, out)
	}
	for _, leaked := range []string{"AKIAIOSFODNN7EXAMPLE", "ghp_1234567890abcdef1234567890", "sk-proj-abcdefghijklmnopqrstuvwx", "supersecretvalue123"} {
		if strings.Contains(out, leaked) {
			t.Errorf("secret %q was not redacted in %q", leaked, out)
		}
	}
}

func TestIsCredentialFile(t *testing.T) {
	blocked := []string{
		"/home/user/.codex/auth.json",
		"/proj/.env",
		"/proj/.env.production",
		"/proj/server.pem",
		"/proj/private.key",
		"/home/user/cookies.sqlite",
	}
	for _, p := range blocked {
		if !IsCredentialFile(p) {
			t.Errorf("expected %q to be blocked as credential file", p)
		}
	}
	allowed := []string{
		"/proj/README.md",
		"/proj/SECURITY.md",
		"/proj/CLAUDE.md",
		"/proj/main.go",
	}
	for _, p := range allowed {
		if IsCredentialFile(p) {
			t.Errorf("expected %q to be allowed", p)
		}
	}
}
