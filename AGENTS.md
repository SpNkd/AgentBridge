# AGENTS.md — AgentBridge Continuation Protocol

This repository uses **AgentBridge** for cross-agent memory and continuity.

## When the user says "Продолжай" or "Continue"

1. **Retrieve Project Context**:
   - **Preferred (MCP)**: Call `get_project_context` (with `level: "standard"` or `"detailed"`).
   - **Fallback (CLI)**: Run `./agentbridge context --level standard` (or `agentbridge context --level standard`).
   - **Fallback (File-first)**: Read `~/.agentbridge/projects/agentbridge-*/GOAL.md`, `STATE.md`, `TASKS.md`, `HANDOFF.md`, and `decisions/*.md`.
   - Context retrieval syncs available project histories first. Handoff and checkpoint files are optional; the current task can resume without them.
2. **Verify Against Live Repository**:
   - Run `git status` and `git log -n 5` to confirm actual repository state against `STATE.md`.
   - Inspect any open tasks in `TASKS.md` and `HANDOFF.md`.
3. **Continue Work & Update Shared Memory**:
   - Continue the current unfinished task. All harnesses and sessions are interchangeable peers; do not assign roles or task ownership to a particular harness.
   - Record only new semantic information. Prefer `agentbridge finish` (or an MCP equivalent when available) to collect Git/import facts automatically. Checkpoints and handoffs are optional conveniences, never prerequisites for switching or resuming.

## Engineering Rules for This Repository

- Language: Go (`CGO_ENABLED=0` buildable).
- Keep source files concise (target <= 400 lines per file) and avoid circular package dependencies.
- Never commit secrets or index credential files.
- Verify changes with `go test ./...`, `go test -race ./...`, and `go vet ./...`.
