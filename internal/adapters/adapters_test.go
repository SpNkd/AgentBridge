package adapters

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
)

func TestClaudeIncrementalAndPartialWrite(t *testing.T) {
	claudeHome := t.TempDir()
	projDir := filepath.Join(claudeHome, "projects", "-tmp-myproj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sessFile := filepath.Join(projDir, "sess-1.jsonl")
	line1 := `{"type":"user","timestamp":"2026-11-27T10:00:00Z","sessionId":"sess-1","cwd":"/tmp/myproj","message":{"role":"user","content":"Hello Claude"}}` + "\n"
	partialLine2 := `{"type":"assistant","timestamp":"2026-11-27T10:00:05Z","sessionId":"sess-1","message":{"role":"assistant","content":"Incomp`
	if err := os.WriteFile(sessFile, []byte(line1+partialLine2), 0o600); err != nil {
		t.Fatal(err)
	}

	ad := &ClaudeAdapter{CustomHome: claudeHome}
	sessions, err := ad.DiscoverSessions()
	if err != nil || len(sessions) != 1 {
		t.Fatalf("expected 1 session, got %d (err=%v)", len(sessions), err)
	}

	res1, err := ad.ImportIncremental(sessions[0], index.Watermark{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res1.Events) != 1 || res1.Events[0].Content != "Hello Claude" {
		t.Fatalf("expected 1 complete event, got %+v", res1.Events)
	}
	if res1.NewWatermark.ByteOffset != int64(len(line1)) {
		t.Fatalf("expected watermark offset %d, got %d", len(line1), res1.NewWatermark.ByteOffset)
	}

	// Complete the second line.
	fullLine2 := `{"type":"assistant","timestamp":"2026-11-27T10:00:05Z","sessionId":"sess-1","message":{"role":"assistant","content":"Complete reply"}}` + "\n"
	if err := os.WriteFile(sessFile, []byte(line1+fullLine2), 0o600); err != nil {
		t.Fatal(err)
	}
	res2, err := ad.ImportIncremental(sessions[0], res1.NewWatermark)
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Events) != 1 || res2.Events[0].Content != "Complete reply" {
		t.Fatalf("expected 1 incremental event, got %+v", res2.Events)
	}
}

func TestAntigravityUnwrapAndToolSteps(t *testing.T) {
	agyHome := t.TempDir()
	logsDir := filepath.Join(agyHome, "antigravity", "brain", "11111111-2222-3333-4444-555555555555", ".system_generated", "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(logsDir, "transcript_full.jsonl")
	content := `{"step_index":0,"type":"USER_INPUT","created_at":"2026-11-27T10:00:00Z","content":"<USER_REQUEST>\nBuild AgentBridge\n</USER_REQUEST>\n<ADDITIONAL_METADATA>foo</ADDITIONAL_METADATA>"}` + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-11-27T10:00:02Z","content":"Starting build"}` + "\n" +
		`{"step_index":2,"type":"COMMAND_STATUS","status":"DONE","created_at":"2026-11-27T10:00:04Z","content":"go test ./... PASS"}` + "\n"
	if err := os.WriteFile(transcript, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	ad := &AntigravityAdapter{CustomHome: agyHome}
	sessions, err := ad.DiscoverSessions()
	if err != nil || len(sessions) != 1 {
		t.Fatalf("expected 1 antigravity session, got %d (err=%v)", len(sessions), err)
	}
	res, err := ad.ImportIncremental(sessions[0], index.Watermark{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 3 {
		t.Fatalf("expected 3 events, got %d", len(res.Events))
	}
	if res.Events[0].Content != "Build AgentBridge" {
		t.Fatalf("expected unwrapped user request, got %q", res.Events[0].Content)
	}
	if res.Events[2].Type != model.EventCommandResult {
		t.Fatalf("expected EventCommandResult, got %s", res.Events[2].Type)
	}
}

func TestAntigravityWorkspaceURIStopsAtC1Control(t *testing.T) {
	home := t.TempDir()
	workspace := t.TempDir()
	sessionID := "8df4182e-86cd-4299-bb29-65c1b12dffe3"
	logsDir := filepath.Join(home, "antigravity", "brain", sessionID, ".system_generated", "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(logsDir, "transcript_full.jsonl")
	if err := os.WriteFile(transcript, []byte("{\"type\":\"USER_INPUT\",\"content\":\"Continue\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	protobuf := append([]byte("session "+sessionID+" file://"+filepath.ToSlash(workspace)), 0x92)
	protobuf = append(protobuf, []byte(" trailing protobuf field")...)
	if err := os.WriteFile(filepath.Join(home, "antigravity", "agyhub_summaries_proto.pb"), protobuf, 0o600); err != nil {
		t.Fatal(err)
	}

	sessions, err := (&AntigravityAdapter{CustomHome: home}).DiscoverSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 {
		t.Fatalf("expected one Antigravity session, got %d", len(sessions))
	}
	if sessions[0].Workspace != workspace {
		t.Fatalf("workspace URI included protobuf control byte: got %q, want %q", sessions[0].Workspace, workspace)
	}
}
