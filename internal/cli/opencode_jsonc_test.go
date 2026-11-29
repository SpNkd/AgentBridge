package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenCodeJSONCSetupAndRemovePreservesOtherSettings(t *testing.T) {
	cases := []struct {
		name   string
		major  int
		source string
		want   string
	}{
		{name: "V1 JSONC existing MCP", major: 1, source: `{
  // Existing project settings remain intact.
  "plugin": ["keep-me"],
  "mcp": {"playwright": {"type": "local", "command": ["playwright"]},},
}`, want: "playwright"},
		{name: "V2 JSON creates MCP subtree", major: 2, source: `{"plugin":["keep-me"]}`, want: "servers"},
		{name: "V1 new config", major: 1, source: `{}`, want: "enabled"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			updated, err := addOpenCodeEntry([]byte(tc.source), tc.major)
			if err != nil {
				t.Fatal(err)
			}
			if !hasOpenCodeEntry(updated, tc.major) {
				t.Fatalf("entry not recognized in %s", updated)
			}
			if !strings.Contains(string(updated), tc.want) || !strings.Contains(string(updated), "keep-me") && strings.Contains(tc.source, "keep-me") {
				t.Fatalf("existing config lost or target shape missing: %s", updated)
			}
			removed, err := removeOpenCodeEntry(updated, tc.major)
			if err != nil {
				t.Fatal(err)
			}
			if hasOpenCodeEntry(removed, tc.major) {
				t.Fatalf("entry remains after removal: %s", removed)
			}
			if strings.Contains(tc.source, "keep-me") && !strings.Contains(string(removed), "keep-me") {
				t.Fatalf("unrelated setting was lost: %s", removed)
			}
			if err := validateJSONC(removed); err != nil {
				t.Fatalf("removed config is invalid: %v\n%s", err, removed)
			}
		})
	}
}

func TestVerifyAgentBridgeCLIRequiresCurrentResumeProtocol(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agentbridge")
	current := "#!/bin/sh\nif [ \"$1\" = context ]; then echo '--since --max-tokens'; exit 0; fi\nif [ \"$1\" = finish ] && [ \"$2\" = --help ]; then exit 0; fi\nexit 1\n"
	if err := os.WriteFile(path, []byte(current), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := verifyAgentBridgeCLI(path); err != nil {
		t.Fatalf("current CLI rejected: %v", err)
	}
	old := "#!/bin/sh\nif [ \"$1\" = context ]; then echo context; exit 0; fi\nexit 1\n"
	if err := os.WriteFile(path, []byte(old), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := verifyAgentBridgeCLI(path); err == nil {
		t.Fatal("outdated CLI accepted")
	}
}

func TestOpenCodeJSONCRefusesDuplicateAndBadInput(t *testing.T) {
	input := []byte(`{"mcp":{"agentbridge":{"type":"local"}}}`)
	if _, err := addOpenCodeEntry(input, 1); err == nil {
		t.Fatal("expected existing MCP entry refusal")
	}
	if _, err := addOpenCodeEntry([]byte(`{"mcp":`), 1); err == nil {
		t.Fatal("expected invalid JSONC error")
	}
}
