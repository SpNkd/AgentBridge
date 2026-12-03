package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/sergpolozov/agentbridge/internal/storage"
	"github.com/spf13/cobra"
)

func opencodeVersion(command string) (string, int, error) {
	cmd := exec.Command(command, "--version")
	out, err := cmd.Output()
	if err != nil {
		return "", 0, err
	}
	version := strings.TrimSpace(string(out))
	major, err := parseOpenCodeMajor(version)
	if err != nil {
		return version, 0, fmt.Errorf("unrecognized OpenCode version %q", version)
	}
	return version, major, nil
}

func parseOpenCodeMajor(version string) (int, error) {
	for _, field := range strings.Fields(version) {
		field = strings.TrimLeft(field, "vV")
		parts := strings.Split(field, ".")
		if len(parts) < 2 {
			continue
		}
		if major, err := strconv.Atoi(parts[0]); err == nil {
			return major, nil
		}
	}
	return 0, fmt.Errorf("version number not found")
}

func projectOpenCodeConfig(root string) string {
	for _, rel := range []string{"opencode.jsonc", "opencode.json", filepath.Join(".opencode", "opencode.jsonc"), filepath.Join(".opencode", "opencode.json")} {
		path := filepath.Join(root, rel)
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return filepath.Join(root, "opencode.json")
}

func opencodeEntry(major int) (string, string) {
	if major >= 2 {
		return "servers", `"agentbridge": {"type": "local", "command": ["agentbridge", "mcp"], "disabled": false}`
	}
	return "", `"agentbridge": {"type": "local", "command": ["agentbridge", "mcp"], "enabled": true}`
}

func mcpConfigSnippet(major int) string {
	if major >= 2 {
		return `{"mcp":{"servers":{"agentbridge":{"type":"local","command":["agentbridge","mcp"],"disabled":false}}}}`
	}
	return `{"mcp":{"agentbridge":{"type":"local","command":["agentbridge","mcp"],"enabled":true}}}`
}

func newOpenCodeSetupCmd(env *appEnv) *cobra.Command {
	var dryRun, yes bool
	cmd := &cobra.Command{Use: "opencode", Args: cobra.NoArgs, Short: "Set up project-scoped OpenCode MCP integration", RunE: func(cmd *cobra.Command, _ []string) error {
		proj, _, err := env.resolveProject(true)
		if err != nil {
			return err
		}
		version, major, verErr := opencodeVersion("opencode")
		if verErr != nil {
			return fmt.Errorf("detect OpenCode version: %w", verErr)
		}
		if major < 1 || major > 2 {
			return fmt.Errorf("OpenCode major version %d is not supported for automatic setup", major)
		}
		path := projectOpenCodeConfig(proj.CanonicalPath)
		original, readErr := os.ReadFile(path)
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			return readErr
		}
		updated, err := addOpenCodeEntry(original, major)
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "OpenCode %s project config: %s\n", version, path)
		fmt.Fprintf(cmd.OutOrStdout(), "MCP command: agentbridge mcp (binds to the OpenCode project working directory)\n")
		fmt.Fprintf(cmd.OutOrStdout(), "Version-specific entry: %s\n", mcpConfigSnippet(major))
		fmt.Fprintln(cmd.OutOrStdout(), "CLI fallback: agentbridge context --level standard; agentbridge context --since <revision>")
		bridgePath, bridgeErr := exec.LookPath("agentbridge")
		if bridgeErr == nil {
			bridgeErr = verifyAgentBridgeCLI(bridgePath)
		}
		if bridgeErr != nil {
			fmt.Fprintf(cmd.OutOrStdout(), "AgentBridge CLI: NOT READY (%v). Install this build before enabling MCP.\n", bridgeErr)
		} else {
			fmt.Fprintf(cmd.OutOrStdout(), "AgentBridge CLI: PASS (%s supports context revisions and finish).\n", bridgePath)
		}
		if dryRun {
			fmt.Fprintln(cmd.OutOrStdout(), "Dry run; no files changed.")
			return nil
		}
		if !yes {
			return fmt.Errorf("configuration is ready; rerun with --yes to write this project-level change")
		}
		if bridgeErr != nil {
			return fmt.Errorf("refusing to configure an outdated AgentBridge CLI: %w", bridgeErr)
		}
		if bytesEqual(original, updated) {
			fmt.Fprintln(cmd.OutOrStdout(), "OpenCode AgentBridge entry already configured.")
			return nil
		}
		if err := writeOpenCodeConfig(path, updated); err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), "OpenCode project MCP configuration updated.")
		return nil
	}}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Show version-specific project config without writing")
	cmd.Flags().BoolVar(&yes, "yes", false, "Confirm writing the project-level OpenCode config")
	return cmd
}

func verifyAgentBridgeCLI(command string) error {
	contextHelp, err := exec.Command(command, "context", "--help").Output()
	if err != nil || !strings.Contains(string(contextHelp), "--since") || !strings.Contains(string(contextHelp), "--max-tokens") {
		return fmt.Errorf("%s lacks revision-aware context; rebuild and install AgentBridge 0.2", command)
	}
	if err := exec.Command(command, "finish", "--help").Run(); err != nil {
		return fmt.Errorf("%s lacks the iteration finish command; rebuild and install AgentBridge 0.2", command)
	}
	return nil
}

func newOpenCodeVerifyCmd(env *appEnv) *cobra.Command {
	return &cobra.Command{Use: "opencode", Args: cobra.NoArgs, Short: "Verify project OpenCode integration", RunE: func(cmd *cobra.Command, _ []string) error {
		proj, _, err := env.resolveProject(false)
		if err != nil {
			return err
		}
		version, major, err := opencodeVersion("opencode")
		if err != nil {
			return fmt.Errorf("OpenCode unavailable: %w", err)
		}
		path := projectOpenCodeConfig(proj.CanonicalPath)
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !hasOpenCodeEntry(data, major) {
			return fmt.Errorf("AgentBridge MCP entry not found in %s", path)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "PASS: OpenCode %s project config references AgentBridge without a fixed project ID.\n", version)
		return nil
	}}
}

func newOpenCodeRemoveCmd(env *appEnv) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{Use: "opencode", Args: cobra.NoArgs, Short: "Remove only the AgentBridge entry from project OpenCode config", RunE: func(cmd *cobra.Command, _ []string) error {
		proj, _, err := env.resolveProject(false)
		if err != nil {
			return err
		}
		_, major, err := opencodeVersion("opencode")
		if err != nil {
			return err
		}
		path := projectOpenCodeConfig(proj.CanonicalPath)
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !yes {
			return fmt.Errorf("rerun with --yes to remove only the AgentBridge MCP entry from %s", path)
		}
		updated, err := removeOpenCodeEntry(data, major)
		if err != nil {
			return err
		}
		if err := writeOpenCodeConfig(path, updated); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Removed AgentBridge MCP entry from %s\n", path)
		return nil
	}}
	cmd.Flags().BoolVar(&yes, "yes", false, "Confirm removing the AgentBridge entry")
	return cmd
}

func writeOpenCodeConfig(path string, data []byte) error {
	mode := os.FileMode(0o600)
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to replace symlinked OpenCode config %s", path)
		}
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	return storage.AtomicWriteFile(path, data, mode)
}
