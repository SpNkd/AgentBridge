# AgentBridge — Universal AI Agent Memory

**AgentBridge** is local-first shared project memory for interchangeable harnesses: Claude Code, Codex, Gemini CLI, Antigravity, OpenCode, and other connected clients. It preserves goals, requirements, state, decisions, tasks, and normalized session history so a new or existing session can resume the same unfinished work.

When you switch harnesses and type **"Продолжай"** (or **"Continue"**), the client retrieves current project context. MCP `get_project_context` syncs available histories first; CLI `agentbridge context` does the same by default. Checkpoints and handoffs can help recovery, but are not required to switch or continue.

## Key Features

- **Single Standalone Binary**: Pure Go (`CGO_ENABLED=0`), no Python, no Node.js, no Docker, no HTTP server, no mandatory LLM APIs.
- **File-First Source of Truth**: Human-readable Markdown (`GOAL.md`, `STATE.md`, `TASKS.md`, `HANDOFF.md`, `memory/`, `decisions/`, `checkpoints/`) + normalized JSONL (`events.jsonl`, `sessions/`) + TOML (`config.toml`).
- **Rebuildable SQLite FTS5 Index**: Powered by `modernc.org/sqlite` (pure Go). Deleting `index.db` never loses memory (`agentbridge reindex`).
- **5 Provider Adapters**: Claude Code, Codex, Gemini CLI, Antigravity, and OpenCode — read-only source access, project-scoped incremental imports, partial-write safety, and deduplication.
- **Strict Project Isolation**: Matches projects by canonical path, Git root, worktrees, and explicit aliases. Never merges projects by name or Git remote alone. Global user memory (`~/.agentbridge/global/`) is strictly separated.
- **Security by Default**: Pre-write secret redaction, credential file exclusion, `0700`/`0600` permissions, and project-bound MCP sessions.
- **Interactive TUI**: Bubble Tea + Lip Gloss + Bubbles + Glamour with 9 views, keyboard navigation, light/dark themes.

## Build & Install

```sh
CGO_ENABLED=0 go build -o agentbridge ./cmd/agentbridge
# Optional: install into PATH
install -m 0755 agentbridge /usr/local/bin/agentbridge
agentbridge --version
```

## Quick Start

```sh
# 1. Initialize AgentBridge in your project
agentbridge init --goal "Build and ship feature X"

# 2. Check environment & agent stores
agentbridge doctor

# 3. Sync local agent sessions & project instructions
agentbridge sync

# 4. Generate Context Pack (Markdown or JSON)
agentbridge context --level standard
agentbridge context --level detailed --json
agentbridge context --since <revision>   # fetch only changes since a previous pack
agentbridge stats                       # inspect context, memory, schemas, imports, and reported usage

# 5. Launch interactive TUI
agentbridge
```

## Connecting Agents (MCP stdio + Fallback)

All connected harnesses are peers. Their sessions can add requirements and any session can resume the same current task. Use `agentbridge integrations` for setup guidance. Make sure `agentbridge` on `PATH` is the current build (doctor checks revision-aware context and `finish`). For OpenCode, run `agentbridge integrations setup opencode --dry-run`, then `agentbridge integrations setup opencode --yes` to write a reversible project-level MCP entry. Setup also supports verify and remove commands.

- **Claude Code**:
  ```sh
  claude mcp add agentbridge -- agentbridge mcp --project /path/to/repo
  ```
- **Codex CLI / Desktop** (`~/.codex/config.toml`):
  ```toml
  [mcp_servers.agentbridge]
  command = "agentbridge"
  args = ["mcp", "--project", "/path/to/repo"]
  ```
- **Gemini CLI / Antigravity** (`mcp_config.json`):
  ```json
  {
    "mcpServers": {
      "agentbridge": {
        "command": "agentbridge",
        "args": ["mcp", "--project", "/path/to/repo"]
      }
    }
  }
  ```
- **Removing Integrations**:
  - Claude Code: `claude mcp remove agentbridge`
  - Codex / Gemini / Antigravity: remove the `agentbridge` entry from `config.toml` or `mcp_config.json`. Your `~/.agentbridge/` project files remain intact until you explicitly delete them.

## Documentation

- [AGENTS.md](AGENTS.md) — Instructions for AI agents continuing work in this repository
- [RESEARCH.md](RESEARCH.md) — Upstream analysis (`showagent`, `cli-continues`, `icm`) & architectural decision
- [ARCHITECTURE.md](ARCHITECTURE.md) — Modular monolith design, storage layout, concurrency, and Context Engine
- [COMPATIBILITY.md](COMPATIBILITY.md) — Provider compatibility matrix and verified limitations, including OpenCode
- [SECURITY.md](SECURITY.md) — Threat model, secret redaction, isolation, and cloud-model risks
- [STATUS.md](STATUS.md) & [TEST_REPORT.md](TEST_REPORT.md) — Current status and verification results
