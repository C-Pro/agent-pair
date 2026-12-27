package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/cpro/agent-pair/pkg/protocol"
)

type CodexAgent struct{}

func init() {
	Register(&CodexAgent{})
}

func (c *CodexAgent) Name() string {
	return "codex"
}

func (c *CodexAgent) Available() bool {
	_, err := exec.LookPath("codex")
	return err == nil
}

func (c *CodexAgent) DefaultCallsign(model string) string {
	return "codex"
}

func (c *CodexAgent) BuildLaunchCommand(opts LaunchOptions) ([]string, map[string]string, error) {
	// Use inline mode to keep clean scrollback
	cmd := []string{"codex", "--no-alt-screen"}

	if opts.Model != "" {
		cmd = append(cmd, "-m", opts.Model)
	}

	if opts.ReadOnly {
		// read-only is an OS-level sandbox, not a prompt instruction: the
		// model's shell commands cannot write outside it.
		cmd = append(cmd, "-s", "read-only")
		// Escalation out of the sandbox needs a person. Without this the model
		// decides for itself when to ask.
		if supportsFlag("codex", "untrusted") {
			cmd = append(cmd, "-a", "untrusted")
		} else {
			cmd = append(cmd, "-a", "on-request")
		}
	} else {
		cmd = append(cmd, "-s", "workspace-write", "-a", "never")
	}

	if opts.Cwd != "" {
		// Pin the sandbox root instead of inheriting whatever directory
		// the pane happens to start in.
		cmd = append(cmd, "-C", opts.Cwd)
	}

	var env map[string]string
	if dir := os.Getenv("CODEX_HOME"); dir != "" {
		absDir, err := filepath.Abs(dir)
		if err != nil {
			return nil, nil, fmt.Errorf("could not resolve CODEX_HOME %q: %w", dir, err)
		}
		// Keep the follower on the same CODEX_HOME as ListModels(), even when
		// the multiplexer server has a different environment or working dir.
		env = map[string]string{"CODEX_HOME": absDir}
	}

	return cmd, env, nil
}

func (c *CodexAgent) IsReady(screenOutput string) bool {
	clean := protocol.CleanTUIArtifacts(screenOutput)
	if !strings.Contains(clean, "Codex") && !strings.Contains(clean, "OpenAI") {
		return false
	}

	// If the latest model status indicates it is still initializing, wait.
	if lastModelIdx := strings.LastIndex(clean, "model:"); lastModelIdx != -1 {
		modelLine := clean[lastModelIdx:]
		if endLine := strings.Index(modelLine, "\n"); endLine != -1 {
			modelLine = modelLine[:endLine]
		}
		if strings.Contains(modelLine, "loading") {
			return false
		}
	}

	// Folder trust prompt phrases across different Codex CLI / OS versions.
	trustPhrases := []string{
		"Do you trust the contents of this directory?",
		"Trust this folder?",
		"Trust and continue",
		"Press enter to continue",
		"1. Yes, continue",
	}

	lastTrustIdx := -1
	for _, phrase := range trustPhrases {
		if idx := strings.LastIndex(clean, phrase); idx > lastTrustIdx {
			lastTrustIdx = idx
		}
	}

	// If a trust prompt was displayed, ensure the user has answered it and
	// Codex has rendered an active input prompt after the trust dialog.
	if lastTrustIdx != -1 {
		lastPromptIdx := strings.LastIndex(clean, "Ask Codex to do anything")
		if lastPromptIdx <= lastTrustIdx {
			return false
		}
	}

	return true
}

var codexBusyHint = regexp.MustCompile(`(?i)\besc\s+(?:to\s+)?(?:interrupt|cancel)\b`)

func (c *CodexAgent) IsTurnFinished(screenOutput string, callsign string, turnID string) bool {
	// Codex can frame a progress update before running tools. Its live
	// activity or approval hint appears below that update. Older hints can
	// remain in scrollback, so only a closer after the last hint counts.
	clean := protocol.StripANSI(screenOutput)
	offset := 0
	if hints := codexBusyHint.FindAllStringIndex(clean, -1); len(hints) > 0 {
		offset = hints[len(hints)-1][1]
	}
	return protocol.HasTurnFinishedAfter(clean, callsign, turnID, offset)
}

func (c *CodexAgent) StopCommand() string {
	return "exit"
}

type codexModelsCache struct {
	Models []struct {
		Slug       string `json:"slug"`
		Visibility string `json:"visibility"`
	} `json:"models"`
}

func codexHomeDir() (string, error) {
	if dir := os.Getenv("CODEX_HOME"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("could not resolve home directory for Codex model cache: %w", err)
	}
	return filepath.Join(home, ".codex"), nil
}

// ListModels reports the models cached by the local Codex CLI installation in
// ${CODEX_HOME:-~/.codex}/models_cache.json. Cached slugs are discovery hints
// only and do not guarantee that the current account is entitled to use them.
func (c *CodexAgent) ListModels() ([]string, error) {
	codexDir, err := codexHomeDir()
	if err != nil {
		return nil, err
	}
	cachePath := filepath.Join(codexDir, "models_cache.json")
	data, err := os.ReadFile(cachePath)
	if err != nil {
		return nil, fmt.Errorf("could not read codex model cache at %s (%v); launch codex once to populate it or pass --model explicitly", cachePath, err)
	}

	var cache codexModelsCache
	if err := json.Unmarshal(data, &cache); err != nil {
		return nil, fmt.Errorf("could not parse codex model cache at %s: %w", cachePath, err)
	}

	seen := make(map[string]bool)
	var models []string
	for _, m := range cache.Models {
		if hasControlChar(m.Slug) {
			continue
		}
		slug := strings.TrimSpace(m.Slug)
		if slug == "" {
			continue
		}
		if m.Visibility != "" && m.Visibility != "list" {
			continue
		}
		if !seen[slug] {
			seen[slug] = true
			models = append(models, slug)
		}
	}
	sort.Strings(models)
	if len(models) == 0 {
		return nil, fmt.Errorf("no listable models found in codex model cache at %s", cachePath)
	}
	return models, nil
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}
