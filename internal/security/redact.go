package security

import (
	"path/filepath"
	"regexp"
	"strings"
)

const (
	// DirPerm restricts AgentBridge directories to the owner only.
	DirPerm = 0o700
	// FilePerm restricts AgentBridge files to the owner only.
	FilePerm = 0o600
)

type secretPattern struct {
	name string
	re   *regexp.Regexp
}

var secretPatterns = []secretPattern{
	{name: "private_key", re: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)},
	{name: "aws_access_key", re: regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{name: "anthropic_key", re: regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{16,}\b`)},
	{name: "openai_key", re: regexp.MustCompile(`\bsk-(?:proj-)?[A-Za-z0-9_-]{20,}\b`)},
	{name: "google_api_key", re: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{30,}\b`)},
	{name: "github_token", re: regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`)},
	{name: "github_pat", re: regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`)},
	{name: "slack_token", re: regexp.MustCompile(`\bxox[baprs]-[0-9A-Za-z-]{10,}\b`)},
	{name: "stripe_key", re: regexp.MustCompile(`\b[rs]k_(?:live|test)_[0-9a-zA-Z]{16,}\b`)},
	{name: "jwt", re: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`)},
	{name: "bearer_token", re: regexp.MustCompile(`(?i)(authorization\s*[:=]\s*bearer\s+)[^\s"']+`)},
	{name: "generic_kv_secret", re: regexp.MustCompile(`(?i)((?:api[_-]?key|secret|password|passwd|access[_-]?token|refresh[_-]?token|auth[_-]?token|client[_-]?secret)\s*[:=]\s*["']?)([^\s"']{8,})(["']?)`)},
}

// RedactSecrets replaces known credential and token formats with [REDACTED:<type>]
// before any text is persisted to ~/.agentbridge/.
func RedactSecrets(input string) (string, int) {
	if input == "" {
		return input, 0
	}
	count := 0
	out := input
	for _, sp := range secretPatterns {
		switch sp.name {
		case "bearer_token":
			out = sp.re.ReplaceAllStringFunc(out, func(m string) string {
				count++
				sub := sp.re.FindStringSubmatch(m)
				if len(sub) >= 2 {
					return sub[1] + "[REDACTED:bearer_token]"
				}
				return "[REDACTED:bearer_token]"
			})
		case "generic_kv_secret":
			out = sp.re.ReplaceAllStringFunc(out, func(m string) string {
				sub := sp.re.FindStringSubmatch(m)
				if len(sub) >= 4 {
					// Avoid redacting already redacted placeholders.
					if strings.HasPrefix(sub[2], "[REDACTED") {
						return m
					}
					count++
					return sub[1] + "[REDACTED:secret]" + sub[3]
				}
				count++
				return "[REDACTED:secret]"
			})
		default:
			out = sp.re.ReplaceAllStringFunc(out, func(_ string) string {
				count++
				return "[REDACTED:" + sp.name + "]"
			})
		}
	}
	return out, count
}

var blockedFilenames = map[string]bool{
	"auth.json":            true,
	"auth.json.lock":       true,
	"credentials.json":     true,
	"cookies.sqlite":       true,
	".env":                 true,
	".env.local":           true,
	".env.production":      true,
	".netrc":               true,
	".npmrc":               true,
	"id_rsa":               true,
	"id_ed25519":           true,
	"oauth_creds.json":     true,
	"google_accounts.json": true,
}

var blockedExtensions = map[string]bool{
	".pem":  true,
	".key":  true,
	".p12":  true,
	".pfx":  true,
	".kdbx": true,
}

// IsCredentialFile reports whether a file path looks like an authentication,
// cookie, key, or credential file that must never be indexed or imported.
func IsCredentialFile(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	if blockedFilenames[base] {
		return true
	}
	if strings.HasPrefix(base, ".env.") {
		return true
	}
	if strings.Contains(base, "credential") || strings.Contains(base, "secret") || strings.Contains(base, "cookie") {
		// Allow AgentBridge's own SECURITY.md or documentation files.
		if strings.HasSuffix(base, ".md") {
			return false
		}
		return true
	}
	ext := strings.ToLower(filepath.Ext(base))
	return blockedExtensions[ext]
}
