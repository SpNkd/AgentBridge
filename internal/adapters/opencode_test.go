package adapters

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/resolver"
	"github.com/sergpolozov/agentbridge/internal/storage"
)

func TestOpenCodeV1ReadOnlyScopedImportAndIncrementalExport(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace", "demo")
	other := filepath.Join(root, "other")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(root, "opencode.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE session_v2(id TEXT, directory TEXT, title TEXT, time_created INTEGER, time_updated INTEGER, project_id TEXT)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE credential(id TEXT, value TEXT)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO credential VALUES('must-not-read','secret')`)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct{ id, dir string }{{"ses_fixture_01", workspace}, {"ses_other_project", other}} {
		if _, err := db.Exec(`INSERT INTO session_v2(id,directory,title,time_created,time_updated,project_id) VALUES(?,?,?,?,?,?)`, row.id, row.dir, "fixture", 1795798000000, 1795798100000, "prj"); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	verify, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := verify.QueryRow(`SELECT count(*) FROM session_v2 WHERE (directory = ? OR substr(directory, 1, length(?) + 1) = ? || '/')`, workspace, workspace, workspace).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("fixture session missing from db: %d", count)
	}
	var candidate string
	if err := verify.QueryRow(`SELECT id FROM session_v2 WHERE (directory = ? OR substr(directory, 1, length(?) + 1) = ? || '/') ORDER BY time_updated DESC`, workspace, workspace, workspace).Scan(&candidate); err != nil {
		t.Fatalf("candidate query %q: %v", workspace, err)
	}
	if candidate != "ses_fixture_01" {
		t.Fatalf("wrong candidate: %s", candidate)
	}
	_ = verify.Close()

	fixture, err := os.ReadFile("testdata/opencode-v1-export.json")
	if err != nil {
		t.Fatal(err)
	}
	fixturePath := filepath.Join(root, "export.json")
	fixture = []byte(strings.ReplaceAll(string(fixture), "/workspace/demo", workspace))
	if err := os.WriteFile(fixturePath, fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	commandPath := filepath.Join(root, "opencode")
	countPath := filepath.Join(root, "export-count")
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 1.18.18; exit 0; fi\nif [ \"$1\" = \"export\" ]; then echo x >> '" + countPath + "'; cat '" + fixturePath + "'; exit 0; fi\nexit 2\n"
	if err := os.WriteFile(commandPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	a := &OpenCodeAdapter{CustomHome: root, Command: commandPath}
	project := model.Project{ID: "project-1", CanonicalPath: workspace}
	if !resolver.MatchesProject(project, workspace, resolver.GitInfo{}) {
		t.Fatalf("resolver did not match project path: %q", workspace)
	}
	sessions, err := a.DiscoverProjectSessions(project)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].ID != "ses_fixture_01" {
		t.Fatalf("expected project-scoped session only, got %+v", sessions)
	}
	if strings.Contains(strings.Join([]string{sessions[0].ID, sessions[0].SourceFile}, " "), "ses_other_project") {
		t.Fatal("other-project session leaked")
	}
	imported, err := a.ImportIncremental(sessions[0], index.Watermark{ProjectID: project.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(imported.Events) != 4 {
		t.Fatalf("expected user, tool call/result, and assistant events; got %d: %+v", len(imported.Events), imported.Events)
	}
	if imported.Meta.Usage.Input != 120 || imported.Meta.Usage.CacheRead != 30 || imported.Meta.Model != "openai/gpt-test" {
		t.Fatalf("usage metadata not imported: %+v", imported.Meta)
	}
	unchanged, err := a.ImportIncremental(sessions[0], imported.NewWatermark)
	if err != nil || len(unchanged.Events) != 0 {
		t.Fatalf("unchanged session should skip re-export: events=%d err=%v", len(unchanged.Events), err)
	}
	countBytes, err := os.ReadFile(countPath)
	if err != nil || strings.Count(string(countBytes), "x") != 1 {
		t.Fatalf("unchanged session was exported again: count=%q err=%v", countBytes, err)
	}
	if imported.Events[0].Type != model.EventUserMessage || imported.Events[1].Type != model.EventToolCall || imported.Events[2].Type != model.EventToolResult {
		t.Fatalf("event order/types incorrect: %+v", imported.Events)
	}

	var export map[string]any
	if err := json.Unmarshal(fixture, &export); err != nil {
		t.Fatal(err)
	}
	messages := export["messages"].([]any)
	messages = append(messages, map[string]any{"info": map[string]any{"id": "msg_2", "role": "user", "time": map[string]any{"created": float64(1795798200000)}}, "parts": []any{map[string]any{"type": "text", "text": "A later request"}}})
	export["messages"] = messages
	info := export["info"].(map[string]any)
	info["time"].(map[string]any)["updated"] = float64(1795798300000)
	updatedFixture, _ := json.Marshal(export)
	if err := os.WriteFile(fixturePath, updatedFixture, 0o600); err != nil {
		t.Fatal(err)
	}
	sessions[0].UpdatedAt = time.UnixMilli(1795798300000).UTC()
	wm := imported.NewWatermark
	wm.ProjectID = project.ID
	updated, err := a.ImportIncremental(sessions[0], wm)
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Events) != 5 || updated.Events[4].Content != "A later request" {
		t.Fatalf("changed export should return the full snapshot for store deduplication, got %+v", updated.Events)
	}
}

func TestOpenCodeImporterDetectsChangedPartInExistingMessage(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile("testdata/opencode-v1-export.json")
	if err != nil {
		t.Fatal(err)
	}
	fixture = []byte(strings.ReplaceAll(string(fixture), "/workspace/demo", workspace))
	fixturePath := filepath.Join(root, "export.json")
	if err := os.WriteFile(fixturePath, fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	commandPath := filepath.Join(root, "opencode")
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 1.18.18; exit 0; fi\nif [ \"$1\" = \"export\" ]; then cat '" + fixturePath + "'; exit 0; fi\nexit 2\n"
	if err := os.WriteFile(commandPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	a := &OpenCodeAdapter{Command: commandPath}
	sess := DiscoveredSession{ID: "ses_fixture_01", Agent: model.ProviderOpenCode, Workspace: workspace, SourceFile: "opencode:ses_fixture_01", UpdatedAt: time.UnixMilli(1795798100000).UTC()}
	prefix := strings.Repeat("x", 128)
	var original map[string]any
	if err := json.Unmarshal(fixture, &original); err != nil {
		t.Fatal(err)
	}
	messages := original["messages"].([]any)
	assistant := messages[1].(map[string]any)
	parts := assistant["parts"].([]any)
	parts[2].(map[string]any)["text"] = prefix + "old suffix"
	fixture, _ = json.Marshal(original)
	if err := os.WriteFile(fixturePath, fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	first, err := a.ImportIncremental(sess, index.Watermark{ProjectID: "p"})
	if err != nil {
		t.Fatal(err)
	}
	store := storage.NewStore(filepath.Join(root, "memory"), true)
	project, err := store.EnsureProjectLayout(model.Project{ID: "p", Name: "OpenCode test", CanonicalPath: workspace})
	if err != nil {
		t.Fatal(err)
	}
	if added, err := store.AppendEvents(project.ID, first.Events); err != nil || added != len(first.Events) {
		t.Fatalf("store initial snapshot: added=%d err=%v", added, err)
	}
	var export map[string]any
	if err := json.Unmarshal(fixture, &export); err != nil {
		t.Fatal(err)
	}
	messages = export["messages"].([]any)
	assistant = messages[1].(map[string]any)
	parts = assistant["parts"].([]any)
	parts[2].(map[string]any)["text"] = prefix + "new suffix"
	updated, _ := json.Marshal(export)
	if err := os.WriteFile(fixturePath, updated, 0o600); err != nil {
		t.Fatal(err)
	}
	sess.UpdatedAt = sess.UpdatedAt.Add(time.Minute)
	second, err := a.ImportIncremental(sess, first.NewWatermark)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range second.Events {
		if event.Content == prefix+"new suffix" {
			found = true
		}
	}
	if !found {
		t.Fatal("snapshot update to an existing assistant part was missed")
	}
	if added, err := store.AppendEvents(project.ID, second.Events); err != nil || added != 1 {
		t.Fatalf("store suffix-only snapshot update: added=%d err=%v", added, err)
	}
	stored, err := store.ReadSessionEvents(project.ID, model.ProviderOpenCode, sess.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != len(first.Events)+1 || stored[len(stored)-1].Content != prefix+"new suffix" {
		t.Fatalf("suffix-only response update was lost in normalized history: %+v", stored)
	}
}

func TestOpenCodeStablePartIDsAvoidDuplicatesWhenSnapshotShifts(t *testing.T) {
	fixture, err := os.ReadFile("testdata/opencode-v1-export.json")
	if err != nil {
		t.Fatal(err)
	}
	var snapshot openCodeExport
	if err := json.Unmarshal(fixture, &snapshot); err != nil {
		t.Fatal(err)
	}
	store := storage.NewStore(t.TempDir(), true)
	project, err := store.EnsureProjectLayout(model.Project{ID: "p", Name: "test", CanonicalPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	first := snapshot.events(model.ProviderOpenCode)
	if added, err := store.AppendEvents(project.ID, first); err != nil || added != len(first) {
		t.Fatalf("initial snapshot: added=%d err=%v", added, err)
	}
	var inserted openCodeMessage
	if err := json.Unmarshal([]byte(`{"info":{"id":"msg_inserted","role":"user","time":{"created":1795798020000}},"parts":[{"id":"new-part","type":"text","text":"Inserted earlier"}]}`), &inserted); err != nil {
		t.Fatal(err)
	}
	snapshot.Messages = append(snapshot.Messages[:1], append([]openCodeMessage{inserted}, snapshot.Messages[1:]...)...)
	shifted := snapshot.events(model.ProviderOpenCode)
	if added, err := store.AppendEvents(project.ID, shifted); err != nil || added != 1 {
		t.Fatalf("shifted snapshot duplicated old parts: added=%d err=%v", added, err)
	}
	stored, err := store.ReadSessionEvents(project.ID, model.ProviderOpenCode, snapshot.Info.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != len(first)+1 {
		t.Fatalf("expected one inserted event, got %d total", len(stored))
	}
}

func TestOpenCodeNativeV2DatabaseFallbackImportsSession(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "opencode.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`CREATE TABLE session_v2(id TEXT PRIMARY KEY, directory TEXT NOT NULL, title TEXT, agent TEXT, model TEXT, time_created INTEGER, time_updated INTEGER, tokens_input INTEGER, tokens_output INTEGER, tokens_reasoning INTEGER, tokens_cache_read INTEGER, tokens_cache_write INTEGER)`,
		`CREATE TABLE session_message(id TEXT PRIMARY KEY, session_id TEXT, type TEXT, seq INTEGER, data TEXT, time_created INTEGER)`,
		`CREATE TABLE session_part(message_id TEXT, session_id TEXT, ordinal INTEGER, type TEXT, data TEXT)`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	updated := time.Date(2026, 11, 29, 8, 44, 36, 937000000, time.UTC).UnixMilli()
	if _, err := db.Exec(`INSERT INTO session_v2 VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, "ses_v2_native", workspace, "Native V2", "build", `{"providerID":"openai","id":"gpt-v2"}`, updated-60000, updated, 240, 80, 12, 30, 8); err != nil {
		t.Fatal(err)
	}
	userData := `{"id":"msg-user","text":"Продолжай","time":{"created":1795941816937},"metadata":{"agent":"build"}}`
	assistantData := `{"id":"msg-assistant","time":{"created":1795941876000},"model":{"providerID":"openai","id":"gpt-v2"},"tokens":{"input":240,"output":80,"reasoning":12,"cache":{"read":30,"write":8}}}`
	for _, row := range []struct {
		id, role, data string
		seq            int
		created        int64
	}{{"msg-user", "user", userData, 1, updated - 1000}, {"msg-assistant", "assistant", assistantData, 2, updated - 500}} {
		if _, err := db.Exec(`INSERT INTO session_message VALUES(?,?,?,?,?,?)`, row.id, "ses_v2_native", row.role, row.seq, row.data, row.created); err != nil {
			t.Fatal(err)
		}
	}
	for _, part := range []struct {
		message string
		ordinal int
		typ     string
		data    string
	}{{"msg-assistant", 0, "tool", `{"id":"tool-1","type":"tool","name":"bash","state":{"status":"completed","input":{"command":"go test ./..."},"content":[{"type":"text","text":"all packages passed"}]}}`}, {"msg-assistant", 1, "text", `{"id":"text-1","type":"text","text":"Current task restored"}`}, {"msg-assistant", 2, "reasoning", `{"type":"reasoning","text":"internal thought"}`}} {
		if _, err := db.Exec(`INSERT INTO session_part VALUES(?,?,?,?,?)`, part.message, "ses_v2_native", part.ordinal, part.typ, part.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	command := filepath.Join(root, "opencode")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 1.18.18; exit 0; fi\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	a := &OpenCodeAdapter{CustomHome: root, Command: command}
	project := model.Project{ID: "p", CanonicalPath: workspace}
	sessions, err := a.DiscoverProjectSessions(project)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("discover native V2 session: sessions=%+v err=%v", sessions, err)
	}
	imported, err := a.ImportIncremental(sessions[0], index.Watermark{ProjectID: project.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(imported.Events) != 4 || imported.Events[0].Type != model.EventUserMessage || imported.Events[0].Content != "Продолжай" {
		t.Fatalf("native V2 user/tool/assistant events were not normalized: %+v", imported.Events)
	}
	if imported.Events[2].Type != model.EventToolResult || imported.Events[2].Content != "all packages passed" || imported.Events[3].Content != "Current task restored" {
		t.Fatalf("native V2 tool output or response missing: %+v", imported.Events)
	}
	if imported.Meta.Model != "openai/gpt-v2" || imported.Meta.Usage.Input != 240 || imported.NewWatermark.ByteOffset == 0 {
		t.Fatalf("native V2 metadata/watermark missing: meta=%+v watermark=%+v", imported.Meta, imported.NewWatermark)
	}
	unchanged, err := a.ImportIncremental(sessions[0], imported.NewWatermark)
	if err != nil || len(unchanged.Events) != 0 {
		t.Fatalf("unchanged native V2 session should skip export: events=%d err=%v", len(unchanged.Events), err)
	}
}

func TestOpenCodeV2ExportFormat(t *testing.T) {
	data, err := os.ReadFile("testdata/opencode-v2-export.json")
	if err != nil {
		t.Fatal(err)
	}
	var exported openCodeExport
	if err := json.Unmarshal(data, &exported); err != nil {
		t.Fatal(err)
	}
	if exported.Info.directory() != "/workspace/demo" || exported.Info.modelName() != "openai/gpt-next" {
		t.Fatalf("V2 info was not decoded: %+v", exported.Info)
	}
	if exported.Info.created() != 1795798000000 || exported.Info.updated() != 1795798100000 {
		t.Fatalf("V2 RFC3339 times were not decoded: %+v", exported.Info.Time)
	}
	events := exported.events(model.ProviderOpenCode)
	if len(events) != 2 || events[0].Type != model.EventUserMessage || events[1].Content != "Recovered current task" {
		t.Fatalf("V2 transcript decode failed: %+v", events)
	}
}
