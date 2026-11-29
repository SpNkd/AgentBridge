# COMPATIBILITY.md — Provider Compatibility Matrix

AgentBridge accesses local provider stores **strictly read-only** and never bypasses OS permissions or encryption.

| Provider | Session Discovery | User & Agent Messages | Tool Calls & Command Results | File Changes | Long-Term Memory & Rules | Verification Status |
|---|---|---|---|---|---|---|
| **Claude Code** | `~/.claude/projects/<encoded>/*.jsonl` (`CLAUDE_HOME`) | Yes | Yes (`tool_use`, `tool_result`) | Partial (via tool inputs) | `CLAUDE.md`, `CLAUDE.local.md`, `.claude/rules/*` | Synthetic fixtures + local store structure verified |
| **Codex CLI / Desktop** | `~/.codex/sessions/**/rollout-*.jsonl`, `archived_sessions/` (`CODEX_HOME`) | Yes (`event_msg`, `response_item`) | Yes (`function_call`, `function_call_output`) | Partial (via tool inputs) | `AGENTS.md`, `AGENTS.override.md`, `.codex/rules/*` | Synthetic fixtures + local store structure verified |
| **Gemini CLI** | `~/.gemini/tmp/<proj>/chats/session-*.json[l]`, `projects.json` (`GEMINI_CLI_HOME`) | Yes (including `$set` / `$rewindTo` replay) | Yes (`toolCalls`) | Partial (via tool inputs) | `GEMINI.md`, `.gemini/*` | Format implemented from upstream spec; CLI not installed locally |
| **Antigravity CLI / Desktop** | `~/.gemini/antigravity{,-cli,-ide}/brain/<id>/.system_generated/logs/transcript_full.jsonl` (`ANTIGRAVITY_HOME`) | Yes (`<USER_REQUEST>` unwrapped) | Yes (`COMMAND_STATUS`, `RUN_COMMAND`, `*TOOL*`) | Yes (`CODE_ACTION`, `VIEW_FILE`, `WRITE_TO_FILE`) | `.agents/*`, `.agent/rules/*` | Synthetic fixtures + real local transcript mirror; workspace attribution and 9-event project import verified |
| **OpenCode CLI / Desktop** | Project-filtered rows from the read-only SQLite DB; transcript via documented V1/V2 export, with a read-only native `session_v2`/`session_message`/`session_part` fallback when CLI export cannot see V2 rows | Yes | Yes when persisted in source | Partial (through persisted tool data) | Project `AGENTS.md`, `.opencode/AGENTS.md`, `CLAUDE.md` | V1/V2 fixtures, project isolation, and real V1/native V2 imports verified on CLI v1.18.18; one native V2 session imported 243 events. An older V1 session did not persist later MCP parts |

## Honest Limitations

1. **Private Encrypted / Binary Databases**: Antigravity's `conversations/<id>.db` and IDE encrypted protobufs are **not** read. AgentBridge reads only the unencrypted `transcript_full.jsonl` / `transcript.jsonl` display mirrors and workspace summary metadata (`agyhub_summaries_proto.pb` / `jetbox_summaries_proto.pb`).
2. **Codex SQLite Stores**: Codex's `state_5.sqlite` / `thread_history_1.sqlite` are not modified; AgentBridge reads the JSONL rollout files.
3. **Partial Writes**: If an agent is actively writing a JSONL line without a trailing `\n`, AgentBridge pauses the byte-offset watermark at the last complete newline so partial lines are never corrupted or duplicated.
4. **Workspace Attribution**: Sessions without any workspace metadata (e.g., an Antigravity session missing from summary protobufs) are skipped during project sync rather than guessed, preventing cross-project leaks.
5. **OpenCode Usage**: Usage/model fields are imported from exports or native V2 session metadata when present. Import supports common text/tool parts; opaque provider-specific part types are ignored. A previously tested V1 session persisted only its initial MCP tool part. A resumed native V2 session contains tool parts and imports them through the read-only SQLite fallback; absent records in a source session cannot be recovered.
6. **Interchangeability**: Harness roles and task assignments are not modeled. Antigravity → Codex recovery, normal-profile OpenCode → Codex → same OpenCode context retrieval, and the user-confirmed OpenCode → Antigravity continuation passed without handoff. A new language preference entered in OpenCode was imported from its native V2 session and surfaced as `latest_user_request` in the current Codex Context Pack.
