package syncer

import (
	"testing"
	"time"

	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
)

func TestMergeSessionMetaPreservesCumulativeHistory(t *testing.T) {
	started := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	updated := started.Add(time.Hour)
	previous := model.SessionMeta{
		ID: "session", SourceFile: "codex:/tmp/session.jsonl", Agent: model.ProviderCodex,
		FirstPrompt: "original request", LatestPrompt: "previous request", EventCount: 5,
		StartedAt: started, UpdatedAt: updated, Model: "provider/model",
		Usage: model.TokenUsage{Input: 100, Output: 20, CacheRead: 50},
	}
	next := model.SessionMeta{
		ID: "session", SourceFile: previous.SourceFile, Agent: model.ProviderCodex,
		FirstPrompt: "delta first prompt", LatestPrompt: "delta latest prompt", EventCount: 2,
		StartedAt: started.Add(30 * time.Minute), UpdatedAt: updated.Add(time.Minute),
	}
	events := []model.Event{
		{Type: model.EventUserMessage, Content: "original request"},
		{Type: model.EventAgentMessage, Content: "answer"},
		{Type: model.EventUserMessage, Content: "delta latest prompt"},
	}
	merged := mergeSessionMeta(previous, next, events)
	if merged.EventCount != len(events) || merged.FirstPrompt != "original request" || merged.LatestPrompt != "delta latest prompt" {
		t.Fatalf("cumulative prompts/count not merged: %+v", merged)
	}
	if !merged.StartedAt.Equal(started) || !merged.UpdatedAt.Equal(updated.Add(time.Minute)) {
		t.Fatalf("session time bounds regressed: started=%s updated=%s", merged.StartedAt, merged.UpdatedAt)
	}
	if merged.Model != "provider/model" || merged.Usage.Input != 100 || merged.Usage.Output != 20 || merged.Usage.CacheRead != 50 {
		t.Fatalf("cumulative model/usage metadata was lost: %+v", merged)
	}
}

// A freshly built file-based watermark carries no UpdatedAt. Treating that
// empty string as a change rewrites session metadata on every sync and makes
// the shared revision drift between identical queries.
func TestWatermarkAdvancedIgnoresEmptyUpdatedAt(t *testing.T) {
	stored := index.Watermark{FilePath: "sess.jsonl", ByteOffset: 100, LineCount: 4, ModTimeNs: 42, FileSize: 100, UpdatedAt: "2026-11-29T00:00:00Z"}
	fresh := index.Watermark{FilePath: "sess.jsonl", ByteOffset: 100, LineCount: 4, ModTimeNs: 42, FileSize: 100}
	if watermarkAdvanced(stored, fresh) {
		t.Fatal("unchanged source must not count as advanced")
	}
	grown := fresh
	grown.ByteOffset = 160
	grown.LineCount = 5
	if !watermarkAdvanced(stored, grown) {
		t.Fatal("appended source must count as advanced")
	}
	opencode := index.Watermark{FilePath: "opencode:ses_1", ByteOffset: 100, LineCount: 4, ModTimeNs: 42, FileSize: 100, UpdatedAt: "2026-11-29T12:00:00Z"}
	if !watermarkAdvanced(stored, opencode) {
		t.Fatal("provider update timestamp change must count as advanced")
	}
}
