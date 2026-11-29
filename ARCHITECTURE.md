# ARCHITECTURE.md — AgentBridge System Architecture

## 1. Architectural Style

AgentBridge is a **local-first, single-binary modular monolith** written in Go (`CGO_ENABLED=0`).
It has zero external runtime dependencies (no Python, no Node.js, no Docker, no HTTP server, no mandatory LLM API).

Every harness and session is an interchangeable client of the same project state. AgentBridge does not assign roles or task ownership to harnesses. A client can resume at any point, including an unfinished task. Current state is rebuilt from shared Markdown/JSONL, project-scoped imported history, and live Git state. Checkpoint and handoff files are conveniences and never gates for continuation.

## 2. Package Dependency Graph (Acyclic)

```
cmd/agentbridge
  └── internal/cli
        ├── internal/tui        (Bubble Tea, Lip Gloss, Bubbles, Glamour)
        ├── internal/mcp        (official modelcontextprotocol/go-sdk stdio)
        ├── internal/context    (Context Pack synthesis & token budgeting)
        │     └── internal/syncer
        │           ├── internal/adapters (claude, codex, gemini, antigravity, opencode)
        │           ├── internal/resolver (canonical path, git root, worktrees, aliases)
        │           ├── internal/index    (modernc.org/sqlite FTS5, watermarks)
        │           └── internal/storage  (atomic writes, flock, Markdown/JSONL)
        ├── internal/config     (TOML config)
        ├── internal/security   (secret redaction, credential file filter)
        └── internal/model      (pure domain types)
```

## 3. File-First Storage Layout (`~/.agentbridge/`)

- `config.toml` — User settings (TOML).
- `index.db` — **Rebuildable** SQLite FTS5 search index + incremental import watermarks. Not a source of truth.
- `global/` — Strictly isolated global user memory (never attached to a project Context Pack unless explicitly requested).
- `projects/<project-id>/`
  - `project.json` — Canonical path, Git root, worktrees, aliases, optimistic `version`.
  - `GOAL.md` — Current project goal.
  - `STATE.md` — Last observed project & Git state.
  - `TASKS.md` — Tracked open/in-progress/done tasks.
  - `HANDOFF.md` — Latest structured handoff & next concrete step.
  - `memory/*.md` — Durable knowledge entries with YAML frontmatter provenance.
  - `decisions/*.md` — Architectural & engineering decisions with provenance.
  - `checkpoints/*.md` — Point-in-time snapshots.
  - `events.jsonl` — Append-only, deduplicated, secret-redacted normalized timeline.
  - `sessions/<agent>-<id>.jsonl` & `.meta.json` — Per-session normalized logs.
  - `.transactions/` — Replayable project write journals used to recover interrupted multi-file updates.

## 4. Continuation & Context Cost

- `get_project_context` and `agentbridge context` sync available sources before building the default Context Pack. Provider stores remain read-only and imports are restricted to the resolved project/worktrees.
- Context defaults to the 1,500-token estimated standard budget. `--max-tokens` can override it. Estimates use Unicode character count divided by three and are not provider telemetry; truncation is visible.
- Each project revision hashes shared state, decisions, tasks, memory, session metadata, and Git state. `--since <revision>` / MCP `since` returns changed components or an explicit no-change response. Expired revisions fall back to the full current pack.
- `agentbridge finish` accepts only semantic deltas and gathers Git, sync, revision, task and verification evidence automatically. Its journal is replayed on project resolution after interruption. The generated HANDOFF is optional for recovery.

## 5. Concurrency, Locking & Crash Recovery

- **Atomic Writes**: Write to `.tmp.<rand>` in the target directory -> `fsync` -> `os.Rename`.
- **Advisory Locks**: `flock` (Unix) / exclusive lockfile (Windows) around `project.json`, Markdown writes, and `events.jsonl` appends.
- **Optimistic Versioning**: `project.json` carries a monotonic `Version` counter checked on `UpdateProject`.
- **Abrupt Agent Termination**: If an agent crashes without writing `HANDOFF.md`, `ContextPack` detects the gap and synthesizes recovery state from `events.jsonl`, `TASKS.md`, `memory/`, `decisions/`, and live `git status`.
