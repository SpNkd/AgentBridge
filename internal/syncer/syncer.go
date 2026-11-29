package syncer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sergpolozov/agentbridge/internal/adapters"
	"github.com/sergpolozov/agentbridge/internal/config"
	"github.com/sergpolozov/agentbridge/internal/index"
	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/resolver"
	"github.com/sergpolozov/agentbridge/internal/storage"
)

// SyncStats summarizes the result of a project sync run.
type SyncStats struct {
	ProjectID       string         `json:"project_id"`
	SessionsScanned int            `json:"sessions_scanned"`
	SessionsMatched int            `json:"sessions_matched"`
	EventsImported  int            `json:"events_imported"`
	MemoriesUpdated int            `json:"memories_updated"`
	MatchedSessions []string       `json:"matched_session_ids,omitempty"`
	ByAgent         map[string]int `json:"by_agent"`
	Warnings        []string       `json:"warnings,omitempty"`
}

// SyncProject discovers and incrementally imports all sessions and memory files
// belonging strictly to project.
func SyncProject(cfg config.Config, store *storage.Store, db *index.DB, project model.Project) (SyncStats, error) {
	stats := SyncStats{
		ProjectID: project.ID,
		ByAgent:   map[string]int{},
	}
	previousMeta := map[string]model.SessionMeta{}
	metas, err := store.ListSessions(project.ID)
	if err != nil {
		stats.Warnings = append(stats.Warnings, "load session metadata: "+err.Error())
	} else {
		for _, meta := range metas {
			previousMeta[meta.SourceFile] = meta
		}
	}

	reg := adapters.Registry(cfg)
	for _, ad := range reg {
		// 1. Import project instructions / long-term memory files.
		mems, err := ad.DiscoverMemory(project.CanonicalPath)
		if err != nil {
			stats.Warnings = append(stats.Warnings, fmt.Sprintf("%s memory discovery: %v", ad.Name(), err))
		} else {
			for _, m := range mems {
				if _, err := store.SaveMemory(project.ID, m); err == nil {
					stats.MemoriesUpdated++
				} else {
					stats.Warnings = append(stats.Warnings, fmt.Sprintf("%s memory save %s: %v", ad.Name(), m.Title, err))
				}
			}
		}

		// 2. Discover sessions and filter strictly to this project.
		var sessions []adapters.DiscoveredSession
		if scoped, ok := ad.(adapters.ProjectSessionAdapter); ok {
			sessions, err = scoped.DiscoverProjectSessions(project)
		} else {
			sessions, err = ad.DiscoverSessions()
		}
		if err != nil {
			stats.Warnings = append(stats.Warnings, fmt.Sprintf("%s session discovery: %v", ad.Name(), err))
			continue
		}
		gitCache := map[string]resolver.GitInfo{}
		for _, sess := range sessions {
			stats.SessionsScanned++
			if sess.Workspace == "" {
				continue
			}
			canonWS := resolver.Canonicalize(sess.Workspace)
			if !resolver.MatchesProject(project, canonWS, resolver.GitInfo{}) {
				git, ok := gitCache[canonWS]
				if !ok {
					git = resolver.DetectGit(canonWS)
					gitCache[canonWS] = git
				}
				if !resolver.MatchesProject(project, canonWS, git) {
					continue
				}
			}
			stats.SessionsMatched++
			stats.MatchedSessions = append(stats.MatchedSessions, string(sess.Agent)+":"+sess.ID)

			var wm index.Watermark
			haveWM := false
			if db != nil {
				if existing, ok, err := db.GetWatermark(sess.SourceFile); err == nil && ok {
					wm = existing
					haveWM = true
				} else if err != nil {
					stats.Warnings = append(stats.Warnings, fmt.Sprintf("load import watermark %s: %v", sess.SourceFile, err))
				}
			}

			res, err := ad.ImportIncremental(sess, wm)
			if err != nil {
				stats.Warnings = append(stats.Warnings, fmt.Sprintf("import %s: %v", sess.SourceFile, err))
				continue
			}
			if len(res.Events) > 0 {
				added, err := store.AppendEvents(project.ID, res.Events)
				if err != nil {
					stats.Warnings = append(stats.Warnings, fmt.Sprintf("append events %s: %v", sess.ID, err))
					continue
				}
				stats.EventsImported += added
				stats.ByAgent[string(ad.Name())] += added
				if db != nil && added > 0 {
					if err := db.IndexEvents(project.ID, res.Events); err != nil {
						stats.Warnings = append(stats.Warnings, fmt.Sprintf("index events %s: %v", sess.ID, err))
					}
				}
			}

			if len(res.Events) > 0 || !haveWM || watermarkAdvanced(wm, res.NewWatermark) {
				res.Meta.ProjectID = project.ID
				metaID := res.Meta.ID
				if metaID == "" {
					metaID = sess.ID
				}
				metaAgent := res.Meta.Agent
				if metaAgent == "" {
					metaAgent = sess.Agent
				}
				sessionEvents, readErr := store.ReadSessionEvents(project.ID, metaAgent, metaID, 0)
				if readErr != nil && !os.IsNotExist(readErr) {
					stats.Warnings = append(stats.Warnings, fmt.Sprintf("read session events %s: %v", sess.ID, readErr))
					continue // Keep the old metadata and watermark; a later sync can retry.
				}
				res.Meta = mergeSessionMeta(previousMeta[res.Meta.SourceFile], res.Meta, sessionEvents)
				if err := store.SaveSessionMeta(project.ID, res.Meta); err != nil {
					stats.Warnings = append(stats.Warnings, fmt.Sprintf("save session metadata %s: %v", sess.ID, err))
					continue // Leave the watermark behind so a later sync retries safely.
				}
				previousMeta[res.Meta.SourceFile] = res.Meta
			}

			if db != nil {
				res.NewWatermark.ProjectID = project.ID
				// Keep provider-specific incremental markers intact. OpenCode uses
				// the source session's update timestamp to skip unchanged exports.
				if err := db.UpsertWatermark(res.NewWatermark); err != nil {
					stats.Warnings = append(stats.Warnings, fmt.Sprintf("save import watermark %s: %v", sess.ID, err))
				}
			}
		}
	}

	if stats.MemoriesUpdated > 0 && db != nil {
		if _, err := db.RebuildProject(store, project.ID); err != nil {
			stats.Warnings = append(stats.Warnings, "rebuild index after memory sync: "+err.Error())
		}
	}
	return stats, nil
}

// UpdateStateSummary updates STATE.md with the latest sync timestamp and observed facts.
func UpdateStateSummary(store *storage.Store, project model.Project, stats SyncStats) error {
	existing, _ := store.ReadProjectFile(project.ID, "STATE.md")
	git := resolver.GitSnapshot(project.CanonicalPath)
	var b strings.Builder
	fmt.Fprintf(&b, "# State — %s\n\n", project.Name)
	fmt.Fprintf(&b, "- Last Synced: %s\n", time.Now().UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "- Canonical Path: `%s`\n", project.CanonicalPath)
	if git.IsRepo {
		fmt.Fprintf(&b, "- Git Branch: `%s` (`%s`)\n", git.Branch, git.HeadSHA)
		fmt.Fprintf(&b, "- Dirty Files: %d\n", len(git.DirtyFiles))
	}
	fmt.Fprintf(&b, "- Matched Sessions: %d, Events Imported (last sync): %d\n", stats.SessionsMatched, stats.EventsImported)

	if idx := strings.Index(existing, "\n## Notes\n"); idx >= 0 {
		b.WriteString(existing[idx:])
	}
	return store.WriteProjectFile(project.ID, "STATE.md", b.String())
}

// DefaultIndexPath returns ~/.agentbridge/index.db.
func DefaultIndexPath(home string) string {
	return filepath.Join(home, "index.db")
}

// EnsureIndex opens the SQLite FTS5 DB, rebuilding automatically if it was missing.
func EnsureIndex(store *storage.Store, projectID string) (*index.DB, bool, error) {
	idxPath := DefaultIndexPath(store.Home)
	_, statErr := os.Stat(idxPath)
	missing := os.IsNotExist(statErr)
	db, err := index.Open(idxPath)
	if err != nil {
		return nil, false, err
	}
	if missing && projectID != "" {
		_, _ = db.RebuildProject(store, projectID)
	}
	return db, missing, nil
}
