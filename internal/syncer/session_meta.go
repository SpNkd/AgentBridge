package syncer

import (
	"strings"
	"time"

	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
)

// watermarkAdvanced reports whether the incremental source advanced beyond the
// stored watermark. Progress markers are compared field by field: an empty
// UpdatedAt on a freshly built watermark (file-based adapters do not set it)
// must not count as a change, or every sync would rewrite session metadata,
// churn the "sessions" revision component, and destabilize context revisions.
func watermarkAdvanced(prev, next index.Watermark) bool {
	if next.ByteOffset != prev.ByteOffset || next.LineCount != prev.LineCount ||
		next.ModTimeNs != prev.ModTimeNs || next.FileSize != prev.FileSize {
		return true
	}
	return next.UpdatedAt != "" && next.UpdatedAt != prev.UpdatedAt
}

func mergeSessionMeta(previous, next model.SessionMeta, events []model.Event) model.SessionMeta {
	next.EventCount = len(events)
	firstPrompt, latestPrompt := "", ""
	for _, event := range events {
		if event.Type != model.EventUserMessage {
			continue
		}
		prompt := truncatePrompt(event.Content, 160)
		if prompt == "" {
			continue
		}
		if firstPrompt == "" {
			firstPrompt = prompt
		}
		latestPrompt = prompt
	}
	if firstPrompt != "" {
		next.FirstPrompt = firstPrompt
	} else if previous.FirstPrompt != "" {
		next.FirstPrompt = previous.FirstPrompt
	}
	if latestPrompt != "" {
		next.LatestPrompt = latestPrompt
	} else if previous.LatestPrompt != "" {
		next.LatestPrompt = previous.LatestPrompt
	}
	if previous.StartedAt.IsZero() || !next.StartedAt.IsZero() && next.StartedAt.Before(previous.StartedAt) {
		// Keep the earliest known start time.
	} else if !previous.StartedAt.IsZero() {
		next.StartedAt = previous.StartedAt
	}
	if previous.UpdatedAt.After(next.UpdatedAt) {
		next.UpdatedAt = previous.UpdatedAt
	}
	if next.Title == "" {
		next.Title = previous.Title
	}
	if next.Workspace == "" {
		next.Workspace = previous.Workspace
	}
	if next.Model == "" {
		next.Model = previous.Model
	}
	next.Usage.Input = max(next.Usage.Input, previous.Usage.Input)
	next.Usage.Output = max(next.Usage.Output, previous.Usage.Output)
	next.Usage.Reasoning = max(next.Usage.Reasoning, previous.Usage.Reasoning)
	next.Usage.CacheRead = max(next.Usage.CacheRead, previous.Usage.CacheRead)
	next.Usage.CacheWrite = max(next.Usage.CacheWrite, previous.Usage.CacheWrite)
	if next.ImportedAt.IsZero() {
		next.ImportedAt = time.Now().UTC()
	}
	return next
}

func truncatePrompt(prompt string, maxRunes int) string {
	prompt = strings.Join(strings.Fields(strings.TrimSpace(prompt)), " ")
	runes := []rune(prompt)
	if len(runes) <= maxRunes {
		return prompt
	}
	return string(runes[:maxRunes]) + "..."
}
