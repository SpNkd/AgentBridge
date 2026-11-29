package cli

import (
	"fmt"
	"strings"
)

// addOpenCodeEntry edits only the MCP subtree and preserves unrelated JSONC bytes.
func addOpenCodeEntry(source []byte, major int) ([]byte, error) {
	if len(strings.TrimSpace(string(source))) == 0 {
		source = []byte("{}\n")
	}
	if err := validateJSONC(source); err != nil {
		return nil, fmt.Errorf("parse OpenCode JSONC: %w", err)
	}
	servers, entry := opencodeEntry(major)
	mcpOpen, mcpClose, found, err := findTopObject(source, "mcp")
	if err != nil {
		return nil, err
	}
	if !found {
		mcpBody := entry
		if servers != "" {
			mcpBody = `"` + servers + `": {` + entry + `}`
		}
		object := `"mcp": {` + mcpBody + `}`
		return insertObjectProperty(source, object), nil
	}
	if servers != "" {
		open, close, exists, err := findObjectKey(source, mcpOpen, mcpClose, servers)
		if err != nil {
			return nil, err
		}
		if !exists {
			nested := `"` + servers + `": {` + entry + `}`
			return insertObjectPropertyAt(source, mcpClose-1, nested), nil
		}
		mcpOpen, mcpClose = open, close
	}
	if _, _, exists, err := findObjectKey(source, mcpOpen, mcpClose, "agentbridge"); err != nil {
		return nil, err
	} else if exists {
		return nil, fmt.Errorf("an AgentBridge MCP entry already exists; verify or remove it before setup")
	}
	return insertObjectPropertyAt(source, mcpClose-1, entry), nil
}

func hasOpenCodeEntry(source []byte, major int) bool {
	if err := validateJSONC(source); err != nil {
		return false
	}
	open, close, ok, _ := findTopObject(source, "mcp")
	if !ok {
		return false
	}
	servers, _ := opencodeEntry(major)
	if servers != "" {
		open, close, ok, _ = findObjectKey(source, open, close, servers)
		if !ok {
			return false
		}
	}
	_, _, ok, _ = findObjectKey(source, open, close, "agentbridge")
	return ok
}

func removeOpenCodeEntry(source []byte, major int) ([]byte, error) {
	open, close, ok, err := findTopObject(source, "mcp")
	if err != nil {
		return nil, err
	}
	if !ok {
		return source, nil
	}
	servers, _ := opencodeEntry(major)
	if servers != "" {
		open, close, ok, err = findObjectKey(source, open, close, servers)
		if err != nil {
			return nil, err
		}
		if !ok {
			return source, nil
		}
	}
	keyStart, valueEnd, ok, err := findProperty(source, open, close, "agentbridge")
	if err != nil {
		return nil, err
	}
	if !ok {
		return source, nil
	}
	comma := nextSignificant(source, valueEnd, close)
	if comma < close && source[comma] == ',' {
		return append(append([]byte{}, source[:keyStart]...), source[comma+1:]...), nil
	}
	previous := previousSignificant(source, keyStart, open+1)
	if previous >= open && source[previous] == ',' {
		return append(append([]byte{}, source[:previous]...), source[valueEnd:]...), nil
	}
	return append(append([]byte{}, source[:keyStart]...), source[valueEnd:]...), nil
}

func bytesEqual(a, b []byte) bool { return string(a) == string(b) }
