# RESEARCH.md — Upstream Analysis & Architectural Decision

## 1. Overview

This document records the source-code investigation of three upstream projects for **AgentBridge** — a local-first, single-binary Go utility providing universal persistent project memory, context synthesis, CLI, TUI, and MCP stdio integration across **Claude Code**, **Codex CLI/Desktop**, **Gemini CLI**, and **Google Antigravity CLI/Desktop**.

Investigation date: 2026-11-27.

---

## 2. Upstream Projects Analyzed

### 2.1 `aytzey/showagent`
- **Repository**: https://github.com/aytzey/showagent
- **Commit SHA**: `42612a4699eb5ac4338dde9f0669d8d312cd52ae`
- **License**: MIT License (Copyright (c) 2026 Aytug Sezer)
- **Language / Runtime**: Go (`go 1.26.11`), single static binary.
- **Key Dependencies**: `charm.land/bubbletea/v2`, `charm.land/bubbles/v2`, `charm.land/lipgloss/v2`, `github.com/modelcontextprotocol/go-sdk v1.8.0`.
- **Architecture**:
  - `cmd/showagent`: CLI entry point (`list`, `resume`, `convert`, `import`, `mcp`, TUI default).
  - `internal/session`: `ProviderImpl` interface with registry (`codex`, `claude`, `jcode`, `opencode`, `opencode/mimo`, `gemini`, `pi`, `antigravity`).
  - `internal/tui`: Bubble Tea v2 interactive session picker and handoff UI.
  - `internal/mcpserver`: MCP stdio server exposing session listing, reading, and conversion tools.
  - `internal/importer`: Web conversation importers (ChatGPT/Claude share URLs, HTML, JSON).
- **Strengths**:
  - Clean Go provider adapter pattern (`ProviderImpl`) and thorough real-world format handling:
    - **Claude Code**: `~/.claude/projects/<encoded-cwd>/*.jsonl`, symlink-following root, `sessions-index.json` awareness.
    - **Codex**: `~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl`, `archived_sessions/`, `CODEX_HOME` override.
    - **Gemini CLI**: `~/.gemini/tmp/<project>/chats/session-*.json[l]`, `projects.json`, `.project_root`, `$set` / `$rewindTo` replay, `GEMINI_CLI_HOME` override.
    - **Antigravity**: `~/.gemini/antigravity-cli`, `antigravity-ide`, `antigravity` surfaces; `brain/<id>/.system_generated/logs/transcript_full.jsonl` & `transcript.jsonl`; `<USER_REQUEST>` wrapper and injected metadata stripping; protobuf workspace summary decoding (`jetbox_summaries_proto.pb` / `agyhub_summaries_proto.pb`); `ANTIGRAVITY_HOME` override.
  - Honest `docs/compatibility.md` distinguishing source tests vs. synthetic conversion vs. native load vs. model continuation.
- **Limitations for AgentBridge**:
  - **Session-centric, not project-memory-centric**: No persistent project store (`~/.agentbridge/`), no `GOAL.md`, `STATE.md`, `TASKS.md`, `HANDOFF.md`, `memory/`, `decisions/`, or `checkpoints/`.
  - **Drops critical engineering context**: `Transcript()` extracts only `user` and `assistant` text turns; tool calls, command results, file modifications, `CLAUDE.md`/`AGENTS.md`/`GEMINI.md`, and workspace rules are discarded.
  - **No incremental import / deduplication / provenance**: Scans files on demand for listing/conversion rather than maintaining an append-only normalized event log with watermarks and provenance.
  - **No SQLite FTS5 index, no secret redaction before persistence, no strict project resolver** (worktrees, symlinks, aliases, cross-project leak prevention).
  - **Go `internal/` package boundary**: Cannot be imported as a Go library without forking.

### 2.2 `yigitkonur/cli-continues`
- **Repository**: https://github.com/yigitkonur/cli-continues
- **Commit SHA**: `e486cd22a592d89d890cff056624647fbe9cbe80`
- **License**: MIT License (Copyright (c) 2025-2026 Yigit Konur)
- **Language / Runtime**: TypeScript / Node.js (`npx continues`).
- **Architecture**:
  - `src/parsers/*`: Parsers for 15+ tools (Claude, Codex, Gemini, Antigravity, Cursor, Copilot, Cline, Kiro, OpenCode, etc.).
  - `src/utils/tool-extraction.ts`, `tool-summarizer.ts`, `markdown.ts`: Extracts tool calls, modified files, and generates structured Markdown handoff summaries.
  - `docs/parser-documentation/`: Detailed documentation of message schemas, storage formats, and tool-call maps.
- **Strengths**:
  - Excellent schema documentation and tool-call extraction patterns (mapping tool invocations to file edits, shell commands, and errors).
  - Structured handoff prompt generation.
- **Limitations for AgentBridge**:
  - Requires Node.js runtime (explicitly forbidden by AgentBridge requirements).
  - Stateless handoff generator — no persistent local-first memory store, no FTS5 search, no MCP server, no concurrency/locking model.

### 2.3 `rtk-ai/icm`
- **Repository**: https://github.com/rtk-ai/icm
- **Commit SHA**: `0c65d437df03dc362c333ed700f5eae59499b8fa`
- **License**: Apache License 2.0
- **Language / Runtime**: Rust workspace (`icm-core`, `icm-store`, `icm-mcp`, `icm-cli`).
- **Architecture**:
  - SQLite-first storage (`rusqlite` + `sqlite-vec`), optional local embeddings (`fastembed` / ONNX), optional `axum` web UI, optional Postgres/OpenSearch/cloud sync.
- **Strengths**:
  - Cross-tool permanent memory concept, MCP integration, zero-LLM-overhead recall.
- **Limitations for AgentBridge**:
  - Written in Rust (AgentBridge requires Go).
  - **SQLite-as-source-of-truth**: Violates AgentBridge's mandatory **file-first Markdown/JSONL/TOML** architecture where SQLite FTS5 is strictly a rebuildable index.
  - Heavy optional dependencies (ONNX embeddings, `axum` web server, cloud sync) that contradict AgentBridge's lightweight, local-first, no-HTTP-server design.

---

## 3. Local Environment Verification (macOS Apple Silicon)

Verified on this machine (`darwin/arm64`, Go `1.25.5`):
- **Claude Code**: `~/.claude/` present (`CLAUDE.md`, `history.jsonl`, `projects/<encoded-cwd>/`, `settings.json`, `plans/`, `tasks/`). `claude` binary installed at `/Users/sergpolozov/.local/bin/claude`.
- **Codex**: `~/.codex/` present (`config.toml`, `sessions/YYYY/MM/DD/`, `archived_sessions/`, `session_index.jsonl`, `memories_1.sqlite`, `state_5.sqlite`). `codex` CLI not on `PATH` (Desktop/app state present).
- **Gemini CLI**: `~/.gemini/GEMINI.md` present; `~/.gemini/tmp/` not yet populated (no `gemini` CLI on `PATH`).
- **Antigravity**: `~/.gemini/antigravity/` present (`agyhub_summaries_proto.pb`, `antigravity_state.pbtxt`, `brain/<uuid>/.system_generated/logs/transcript_full.jsonl` and `transcript.jsonl`, `conversations/<uuid>.db`, `conversation_summaries.db`, `mcp_config.json`).

---

## 4. Comparison of Architectural Options

| Criterion | Option 1: Fork ShowAgent | Option 2: Wrap ShowAgent CLI / Components | Option 3: Independent Go Implementation (Reusing Proven Patterns) |
|---|---|---|---|
| **Single Go Binary** | Yes | No (requires external `showagent` binary or `internal/` bypass) | **Yes** |
| **File-first Storage (`~/.agentbridge/`)** | Major rewrite of core data model required | Not supported by `showagent` | **Native first-class design** |
| **Tool Calls, File Edits, Memory, Rules** | Dropped by `showagent`'s `Turn` model | Dropped by `showagent` | **Full extraction & normalization** |
| **SQLite FTS5 Rebuildable Index** | Not present | Not present | **Native (`modernc.org/sqlite`, no CGO)** |
| **Project Resolver (Worktrees, Symlinks, Isolation)** | Minimal (`CWD` string) | Minimal (`CWD` string) | **Strict canonical + Git root + alias resolver** |
| **Secret Redaction & Provenance** | Redaction only in preview; no provenance | None | **Mandatory pre-write redaction + full provenance** |
| **Upstream Maintenance Burden** | High (carrying 8 providers, web importer, session conversion) | High (coupled to external CLI output) | **Low (focused on 4 core providers + clean interfaces)** |

---

## 5. Selected Decision & Justification

**Decision**: **Option 3 — Independent Go modular monolith**, reusing proven MIT-licensed format specifications and parsing techniques from `aytzey/showagent` (`42612a4699eb5ac4338dde9f0669d8d312cd52ae`) and tool-extraction patterns from `yigitkonur/cli-continues` (`e486cd22a592d89d890cff056624647fbe9cbe80`), combined with a file-first Markdown/JSONL/TOML memory architecture and a CGO-free SQLite FTS5 rebuildable index.

**Rationale**:
1. **Architecture Fit**: AgentBridge is a *project memory & continuity engine* (goals, state, tasks, decisions, handoffs, incremental events, FTS5 search, strict project isolation), whereas `showagent` is a *session converter/picker*. Forking `showagent` would require replacing its core domain model while maintaining unrelated features (web share scrapers, OpenCode/Pi/jcode/MiMo adapters).
2. **Data Richness**: AgentBridge must capture tool calls, command results, file modifications, `CLAUDE.md`/`AGENTS.md`/`GEMINI.md`, and workspace rules — all of which `showagent` intentionally discards.
3. **Zero-CGO Portability**: Using `modernc.org/sqlite` enables pure-Go SQLite FTS5 builds (`CGO_ENABLED=0`) on macOS Apple Silicon, Linux, and Windows.
4. **Honest Attribution**: Proven parsing rules (e.g., Antigravity's `<USER_REQUEST>` unwrapping, protobuf workspace URI decoding, Gemini CLI's `$set`/`$rewindTo` replay, Claude/Codex JSONL record schemas) are cleanly implemented in dedicated adapter packages with full attribution to `showagent` (MIT).
