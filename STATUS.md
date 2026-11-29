# AgentBridge 0.2 — Development Status

## Product model

Harnesses and sessions are interchangeable peers. Any new or existing connected session may continue the same unfinished task. User requirements are recovered from imported history. Checkpoint and handoff records are optional quality aids.

## Implemented in the working tree

- Context budgets, explicit heuristic token estimates, visible truncation, revisions, `--since`, MCP delta retrieval, and `stats`.
- Markdown Context Pack truncation now backs up to a UTF-8 rune boundary; a regression test reproduced and fixed a split-rune case at the standard byte cap.
- Event storage now detects legacy event-ID collisions caused by changes after the first 128 content bytes, retains the updated payload with a stable version ID, and deduplicates replayed updates.
- OpenCode event IDs now derive from stable message/part IDs rather than snapshot position; migration matches unchanged legacy rows so inserted messages do not duplicate the rest of a session.
- `finish` semantic-delta protocol; gathers Git and import facts and writes tasks, state, decisions, checkpoint, and convenience handoff through a replayable transaction journal.
- OpenCode project-scoped SQLite discovery, V1/V2 export handling, incremental watermarking, tool/result parsing, usage/model metadata, instruction import, integration setup/verify/remove, and `doctor` detection.
- OpenCode 1.18 V2 native session tables are imported read-only when CLI export cannot address a V2-only session; this was verified against the user's 243-event session after CLI export returned `Session not found`.
- OpenCode snapshot deltas now preserve cumulative session metadata and handle edits to existing exported parts; repeated stable instruction syncs keep the shared revision unchanged.
- Recovery from imported user history without a handoff, project isolation, read-only native provider stores, and baseline `.gitignore`.
- Automated cross-harness continuation acceptance (`internal/iteration/acceptance_test.go`): Antigravity, Claude Code, and OpenCode histories import through the normal sync path; the newest cross-harness requirement becomes `latest_user_request` without checkpoint or handoff; a crash journal is replayed with an explicit recovery notice; a new user requirement typed in one harness arrives incrementally in another harness's `--since` delta; an unchanged sync returns the compact `no_changes` envelope.
- Context builds self-heal interrupted multi-file state updates: `BuildContextPack` replays pending crash journals before reading project files and reports `Recovered N interrupted state update(s)` in the recovery-notices section. `RecoverProjectTransactions` returns the recovered count and remains idempotent.
- Fixed revision instability across repeated syncs: file-based adapters never set `Watermark.UpdatedAt`, so every sync rewrote session metadata and churned the `sessions` revision component. The metadata-skip condition now compares actual progress markers (`watermarkAdvanced`); the acceptance test reproduces the drift and passes after the fix.

## Outstanding

- OpenCode transcript import and incremental recovery: **PASS** in isolated and normal profiles, including 243 events from the user's native V2 session after export failure. A new requirement in an isolated existing session became `latest_user_request`; an older normal-profile V1 session did not persist later MCP tool parts.
- Antigravity → Codex history recovery: **PASS** from the real local Antigravity profile. Fixed workspace attribution for session `8df4182e-86cd-4299-bb29-65c1b12dffe3`; the current CLI imported 9 events, and AgentBridge search returns the user's earlier Codex-continuation question with Antigravity provenance.
- Claude Code 2.1.332: **PASS** in an isolated profile with a local model mock; Claude used deferred MCP discovery, called `get_project_context`, and its persisted session imported as 7 events. A new Claude requirement became `latest_user_request` without checkpoint or handoff.
- OpenCode normal-profile → current Codex context continuation: **PASS** using a loopback-only mock model. The initial import had 4 events and stored project/revision/task `t-638fd034`; after same-session resumes, 13 normalized events are imported. Later MCP tool parts are absent from native storage and remain tracked separately.
- Codex → same OpenCode-session continuation: **PASS** using a loopback-only mock. The refreshed Context Pack contained project/revision, active task, the updated catalog memory, and the stored harness-peer decision.
- Incremental resumed-turn OpenCode MCP history: **PARTIAL**. The calls execute, but read-only SQLite inspection found only the original `tool` part persisted; later user prompts and assistant replies import, while resumed tool parts do not appear in native session storage.
- Full user acceptance sequence: **PASS**. Automated coverage in `internal/iteration/acceptance_test.go` exercises three interchangeable harness adapters, crash recovery, requirement capture, incremental deltas, and unchanged revisions. The user confirmed `Продолжай` in OpenCode → `Продолжай` in Antigravity restored current changes. Both sessions are imported. The native V2 OpenCode session also supplies the new requirement `пиши по русски плиз`, which the Codex Context Pack returns as `latest_user_request`.
- Final tested source is installed at `/usr/local/bin/agentbridge`; `cmp`, `doctor`, and `integrations verify opencode` pass. The previous CLI is preserved at `/usr/local/bin/agentbridge.before-0.2-final`.
- Project OpenCode MCP config was written with approval and `integrations verify opencode` passed. The real normal-profile OpenCode → Codex transition is now verified with a local mock provider; no external provider received project context.
- `opencode mcp list` reports AgentBridge connected. OpenCode 1.18.18 invoked `agentbridge_get_project_context` in an isolated CLI run against a loopback-only mock; the returned payload contained the project ID and current revision.
- A standalone local MCP SDK client, OpenCode CLI, and Claude Code CLI have called AgentBridge MCP. The normal-profile OpenCode session and isolated test sessions were imported without a checkpoint or handoff. Two exploratory Claude CLI sessions were accidentally persisted in the normal profile; one contains synthetic test text. AgentBridge memory explicitly marks both IDs and the prompt as test artifacts; no profile files were deleted.
- `LatestUserRequest` filters Codex continuation and environment wrappers and selects by event timestamp, so injected context or late discovery of an older session cannot replace the current requirement; the installed CLI was verified against project history.
- User authorized read-only OpenCode runs that transmit project context/history to MiMo-V2.6-Pro, then deferred that check and asked to continue implementation. Added project-scoped provider `mimo` with `MIMO_API_KEY` and `MIMO_BASE_URL` environment references; `opencode models mimo` confirms exact ID `mimo/mimo-v2.6-pro`. Live test is **READY FOR USER TEST**; no project context has been sent to Xiaomi. The built-in OpenCode Flash model was not substituted.
- Validated a per-run OpenCode Plan policy that disables shell/filesystem/edit tools and allows only `agentbridge_get_project_context`; the exact command is in `TEST_REPORT.md`.
- Revision-aware deltas and the compact `no_changes` envelope were verified previously; a matching revision advances when new Codex session events arrive during synchronization.
- Build, test, race, vet, MCP, fixture, dry-run, and scan results are in `TEST_REPORT.md`.
- Real configured-project context sizes are now in `TEST_REPORT.md`; upper detail levels grew as the imported history became available.
- Repository has no commits. `.gitignore` now excludes local binaries and common credential/key files. No initial commit was created.

## Deferred optional check

The user deferred the authorized live MiMo-V2.6-Pro run. Its OpenCode provider configuration is ready, but no Xiaomi context transfer has been made. This is outside the completed cross-harness continuation goal and does not block it.
