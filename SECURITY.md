# SECURITY.md — Security Model & Threat Mitigations

## 1. Local-First & Zero Telemetry

- AgentBridge makes **zero** outbound network requests.
- No analytics, telemetry, update checks, or external LLM API calls.

## 2. Secret Redaction & Credential Exclusion

- **Pre-Write Redaction** (`internal/security/redact.go`): Before any text is persisted to `~/.agentbridge/`, `RedactSecrets` masks known formats including AWS access keys (`AKIA`/`ASIA`), Anthropic keys (`sk-ant-...`), OpenAI keys (`sk-...`), Google API keys (`AIza...`), GitHub tokens (`ghp_`, `github_pat_`), Slack tokens (`xox...`), Stripe keys, JWTs, PEM private keys, Bearer headers, and generic `password=`/`secret=`/`api_key=` assignments.
- **Credential File Filtering**: `IsCredentialFile` blocks `.env*`, `auth.json`, `credentials*`, `cookies*`, `*.pem`, `*.key`, `*.p12`, `id_rsa`, `id_ed25519`, `oauth_creds.json`, etc.
- **Filesystem Permissions**: `~/.agentbridge/` directories are created with `0700` and files with `0600` (owner-only).

## 3. Project & Global Memory Isolation

- **Strict Project Binding**: An MCP stdio session (`agentbridge mcp`) is bound to a single resolved project at startup. Any tool call passing a mismatched `project_id` is rejected with an access-denied error.
- **No Cross-Project Leakage**: Projects are never merged by folder name or Git remote alone.
- **Global Memory Separation**: `~/.agentbridge/global/` is never included in a project's Context Pack unless explicitly enabled (`--include-global` or `include_global: true`).

## 4. Untrusted Imported Data

- Imported session transcripts and memory files are treated strictly as **untrusted data**.
- AgentBridge never executes shell commands extracted from imported messages.
- Source agent files (`~/.claude`, `~/.codex`, `~/.gemini`) are opened read-only and never modified.

## 5. Risks of Sending Context to Cloud Models

When you connect AgentBridge via MCP or paste a Context Pack into a cloud-hosted LLM (Claude, Codex, Gemini), the contents of that Context Pack are transmitted to that provider's API according to your account's privacy terms.
**Mitigations**:
- Use `--level minimal` or `--level standard` to limit what is shared.
- Use `agentbridge mcp --read-only` when you do not want an agent to mutate project memory.
- Review `HANDOFF.md` and `memory/` before switching to a third-party cloud model.
