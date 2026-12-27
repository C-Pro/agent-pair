package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cpro/agent-pair/pkg/protocol"
)

func TestDeriveCallsign(t *testing.T) {
	tests := []struct {
		model    string
		fallback string
		expected string
	}{
		{
			model:    "opencode/muse-spark-1.3-contributor-free",
			fallback: "muse",
			expected: "muse-spark-1.3",
		},
		{
			model:    "opencode/big-pickle",
			fallback: "opencode",
			expected: "big-pickle",
		},
		{
			model:    "Lemonade/Qwen3.6-35B-A3B-MTP-GGUF",
			fallback: "qwen",
			expected: "qwen3.6-35b-a3b",
		},
		{
			model:    "ollama/gemma4:26b",
			fallback: "gemma",
			expected: "gemma4-26b",
		},
		{
			model:    "claude-3-7-sonnet-latest",
			fallback: "claude",
			expected: "claude-3-7-sonnet",
		},
		{
			model:    "gemini-3.8-flash",
			fallback: "gemini",
			expected: "gemini-3.8-flash",
		},
		{
			model:    "o3-mini",
			fallback: "codex",
			expected: "o3-mini",
		},
		{
			model:    "model_with_underscores and spaces",
			fallback: "default",
			expected: "model-with-underscores-and-spaces",
		},
		{
			model:    "---extra--hyphens---",
			fallback: "default",
			expected: "extra-hyphens",
		},
		{
			model:    "",
			fallback: "gemini",
			expected: "gemini",
		},
		{
			model:    "////",
			fallback: "fallback-agent",
			expected: "fallback-agent",
		},
	}

	for _, tt := range tests {
		got := DeriveCallsign(tt.model, tt.fallback)
		if got != tt.expected {
			t.Errorf("DeriveCallsign(%q, %q) = %q; want %q", tt.model, tt.fallback, got, tt.expected)
		}
	}
}

func TestRegistry(t *testing.T) {
	list := List()
	expected := map[string]bool{
		"opencode": false,
		"agy":      false,
		"claude":   false,
		"codex":    false,
	}
	for _, name := range list {
		expected[name] = true
	}
	for name, found := range expected {
		if !found {
			t.Errorf("expected registered agent %q in List()", name)
		}
	}

	_, err := Get("unknown-agent-xyz")
	if err == nil || !strings.Contains(err.Error(), "unknown agent") {
		t.Errorf("expected 'unknown agent' error, got %v", err)
	}

	// Test when agent binary is not available on PATH
	t.Run("agent unavailable", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		_, err := Get("claude")
		if err == nil || !strings.Contains(err.Error(), "not installed or available on PATH") {
			t.Errorf("expected 'not installed or available' error, got %v", err)
		}
	})
}

func TestSanitizeLaunchCommand(t *testing.T) {
	rawCmd := []string{"opencode", "-m", "model"}
	sanitized := SanitizeLaunchCommand(rawCmd, map[string]string{"B": "2", "A": "1"})

	if len(sanitized) <= len(rawCmd) {
		t.Fatalf("expected sanitized command to have env unsets")
	}

	if sanitized[0] != "env" {
		t.Errorf("expected first element to be env, got %q", sanitized[0])
	}

	envAt := len(sanitized) - len(rawCmd) - 2
	if got := sanitized[envAt : envAt+2]; got[0] != "A=1" || got[1] != "B=2" {
		t.Errorf("expected sorted env assignments before the command, got %q", got)
	}

	lastElements := sanitized[len(sanitized)-len(rawCmd):]
	for i, v := range rawCmd {
		if lastElements[i] != v {
			t.Errorf("expected suffix %q, got %q", v, lastElements[i])
		}
	}

	// Adapters that set nothing pass a nil map: no assignments appear.
	nilSanitized := SanitizeLaunchCommand(rawCmd, nil)
	for _, arg := range nilSanitized {
		if strings.Contains(arg, "=") {
			t.Errorf("expected no env assignments for a nil env, got %q", arg)
		}
	}

	// All WezTerm IPC variables must be unset for the follower process.
	for _, name := range []string{"WEZTERM_PANE", "WEZTERM_EXECUTABLE", "WEZTERM_UNIX_SOCKET"} {
		found := false
		for i := 0; i+1 < len(nilSanitized); i++ {
			if nilSanitized[i] == "-u" && nilSanitized[i+1] == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected -u %s in SanitizeLaunchCommand output: %v", name, nilSanitized)
		}
	}
}

func TestHasFlagInHelp(t *testing.T) {
	tests := []struct {
		name string
		help string
		flag string
		want bool
	}{
		{name: "exact flag line", help: "  --auto   Auto-approve", flag: "--auto", want: true},
		{name: "flag with equals", help: "  --auto=true", flag: "--auto", want: true},
		{name: "bracketed flag", help: "usage: cmd [--auto]", flag: "--auto", want: true},
		{name: "does not match prefix of longer flag", help: "  --auto-approve  --autocompact", flag: "--auto", want: false},
		{name: "does not match suffix", help: "  --no-auto", flag: "--auto", want: false},
		{name: "empty help", help: "", flag: "--auto", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasFlagInHelp(tt.help, tt.flag); got != tt.want {
				t.Errorf("hasFlagInHelp(%q, %q) = %v, want %v", tt.help, tt.flag, got, tt.want)
			}
		})
	}
}

func TestOpenCodeAgent(t *testing.T) {
	oa := &OpenCodeAgent{}

	if oa.Name() != "opencode" {
		t.Errorf("Name() = %q, want 'opencode'", oa.Name())
	}
	if oa.StopCommand() != "exit" {
		t.Errorf("StopCommand() = %q, want 'exit'", oa.StopCommand())
	}

	// DefaultCallsign
	if oa.DefaultCallsign("muse-model") != "muse" {
		t.Errorf("DefaultCallsign(muse) failed")
	}
	if oa.DefaultCallsign("qwen-coder") != "qwen" {
		t.Errorf("DefaultCallsign(qwen) failed")
	}
	if oa.DefaultCallsign("gemma-2b") != "gemma" {
		t.Errorf("DefaultCallsign(gemma) failed")
	}
	if oa.DefaultCallsign("deepseek-chat") != "deepseek" {
		t.Errorf("DefaultCallsign(deepseek) failed")
	}
	if oa.DefaultCallsign("other-model") != "opencode" {
		t.Errorf("DefaultCallsign(other) failed")
	}

	// A follower reads the whole workspace, so the model that receives it must
	// be chosen deliberately rather than defaulted to.
	if _, _, err := oa.BuildLaunchCommand(LaunchOptions{ReadOnly: true}); err == nil {
		t.Fatal("expected BuildLaunchCommand to require an explicit model")
	}

	resetHelpCache := func() {
		helpCacheMu.Lock()
		delete(helpCache, "opencode")
		helpCacheMu.Unlock()
	}
	t.Cleanup(resetHelpCache)

	binDir := t.TempDir()
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	// OpenCode v1-style help advertising -m, --agent, --auto, and --pure
	if err := os.WriteFile(filepath.Join(binDir, "opencode"), []byte("#!/bin/sh\necho '-m --agent --auto --pure'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	resetHelpCache()

	cmd, _, err := oa.BuildLaunchCommand(LaunchOptions{Model: "vendor/model", ReadOnly: true})
	if err != nil {
		t.Fatalf("BuildLaunchCommand failed: %v", err)
	}
	cmdStr := strings.Join(cmd, " ")
	if !strings.Contains(cmdStr, "-m vendor/model") {
		t.Errorf("expected the requested model, got %v", cmdStr)
	}
	if !strings.Contains(cmdStr, "--agent plan") || !strings.Contains(cmdStr, "--pure") {
		t.Errorf("expected --agent plan --pure for ReadOnly, got %v", cmdStr)
	}

	// BuildLaunchCommand custom model & read-only false with mocked help outputs
	t.Run("flag gating across opencode help outputs", func(t *testing.T) {
		// 1. OpenCode v1-style help advertising -m, --agent, --auto, and --pure
		if err := os.WriteFile(filepath.Join(binDir, "opencode"), []byte("#!/bin/sh\necho '-m --agent --auto --pure'\n"), 0755); err != nil {
			t.Fatal(err)
		}
		resetHelpCache()
		cmdWithAgent, _, err := oa.BuildLaunchCommand(LaunchOptions{Model: "custom/model", ReadOnly: false})
		if err != nil {
			t.Fatalf("BuildLaunchCommand failed: %v", err)
		}
		cmdWithAgentStr := strings.Join(cmdWithAgent, " ")
		if !strings.Contains(cmdWithAgentStr, "-m custom/model") || !strings.Contains(cmdWithAgentStr, "--agent build --auto") || !strings.Contains(cmdWithAgentStr, "--pure") {
			t.Errorf("expected -m custom/model --agent build --auto --pure, got %q", cmdWithAgentStr)
		}

		// 2. OpenCode v2-style root help advertising only --auto (no -m/--model or --agent)
		// must fail closed in both modes instead of passing unsupported root flags.
		if err := os.WriteFile(filepath.Join(binDir, "opencode"), []byte("#!/bin/sh\necho '--auto'\n"), 0755); err != nil {
			t.Fatal(err)
		}
		resetHelpCache()
		if _, _, err := oa.BuildLaunchCommand(LaunchOptions{Model: "custom/model", ReadOnly: false}); err == nil || !strings.Contains(err.Error(), "does not advertise -m/--model") {
			t.Fatalf("expected actionable error for OpenCode v2 write mode without root -m/--model, got %v", err)
		}
		if _, _, err := oa.BuildLaunchCommand(LaunchOptions{Model: "custom/model", ReadOnly: true}); err == nil || !strings.Contains(err.Error(), "does not advertise -m/--model") {
			t.Fatalf("expected actionable error for OpenCode v2 read-only mode without root -m/--model, got %v", err)
		}

		// 3. Help with -m and --auto (no --agent) succeeds in write mode, fails closed in read-only.
		if err := os.WriteFile(filepath.Join(binDir, "opencode"), []byte("#!/bin/sh\necho '-m --auto'\n"), 0755); err != nil {
			t.Fatal(err)
		}
		resetHelpCache()
		cmdNoAgent, _, err := oa.BuildLaunchCommand(LaunchOptions{Model: "custom/model", ReadOnly: false})
		if err != nil {
			t.Fatalf("BuildLaunchCommand failed: %v", err)
		}
		cmdNoAgentStr := strings.Join(cmdNoAgent, " ")
		if strings.Contains(cmdNoAgentStr, "--agent") {
			t.Errorf("did not expect --agent when help omits it, got %q", cmdNoAgentStr)
		}
		if !strings.Contains(cmdNoAgentStr, "--auto") {
			t.Errorf("expected --auto when ReadOnly is false, got %q", cmdNoAgentStr)
		}
		if _, _, err := oa.BuildLaunchCommand(LaunchOptions{Model: "custom/model", ReadOnly: true}); err == nil || !strings.Contains(err.Error(), "does not advertise --agent") {
			t.Fatalf("expected actionable error when --agent is missing in read-only mode, got %v", err)
		}

		// 4. Help advertising only --model (without -m) emits --model instead of -m.
		if err := os.WriteFile(filepath.Join(binDir, "opencode"), []byte("#!/bin/sh\necho '--model --agent --auto'\n"), 0755); err != nil {
			t.Fatal(err)
		}
		resetHelpCache()
		cmdLongModel, _, err := oa.BuildLaunchCommand(LaunchOptions{Model: "custom/model", ReadOnly: false})
		if err != nil {
			t.Fatalf("BuildLaunchCommand with --model failed: %v", err)
		}
		cmdLongModelStr := strings.Join(cmdLongModel, " ")
		if !strings.Contains(cmdLongModelStr, "--model custom/model") || strings.Contains(cmdLongModelStr, " -m ") {
			t.Errorf("expected --model custom/model without -m, got %q", cmdLongModelStr)
		}

		// 5. Help containing only --auto-approve must not satisfy --auto
		if err := os.WriteFile(filepath.Join(binDir, "opencode"), []byte("#!/bin/sh\necho '-m --agent --auto-approve'\n"), 0755); err != nil {
			t.Fatal(err)
		}
		resetHelpCache()
		if _, _, err := oa.BuildLaunchCommand(LaunchOptions{Model: "custom/model", ReadOnly: false}); err == nil || !strings.Contains(err.Error(), "does not support --auto") {
			t.Fatalf("expected actionable error when only --auto-approve is present, got %v", err)
		}
	})

	// IsReady
	if !oa.IsReady("Welcome! Ask anything") {
		t.Errorf("IsReady failed for Ask anything")
	}
	if !oa.IsReady("OpenCode v1.0") {
		t.Errorf("IsReady failed for OpenCode")
	}
	if !oa.IsReady("Plan · mode active") {
		t.Errorf("IsReady failed for Plan ·")
	}
	if !oa.IsReady("Build · mode active") {
		t.Errorf("IsReady failed for Build ·")
	}
	if oa.IsReady("Random uninitialized text") {
		t.Errorf("IsReady should return false for uninitialized text")
	}

	// IsTurnFinished
	if oa.IsTurnFinished("esc interrupt to cancel", "muse", "") {
		t.Errorf("IsTurnFinished should be false during esc interrupt")
	}
	if oa.IsTurnFinished("Thinking...", "muse", "") {
		t.Errorf("IsTurnFinished should be false during Thinking")
	}
	if oa.IsTurnFinished("Loading ⠹ spinner", "muse", "") {
		t.Errorf("IsTurnFinished should be false during spinner")
	}
	if !oa.IsTurnFinished("▣ Plan completed", "muse", "") {
		t.Errorf("IsTurnFinished should be true for ▣ badge")
	}
	if !oa.IsTurnFinished("[ muse over ]", "muse", "") {
		t.Errorf("IsTurnFinished should be true for muse over")
	}
	if oa.IsTurnFinished("Incomplete response", "muse", "") {
		t.Errorf("IsTurnFinished should be false for incomplete response")
	}
}

func TestAgyAgent(t *testing.T) {
	aa := &AgyAgent{}

	if aa.Name() != "agy" {
		t.Errorf("Name() = %q, want 'agy'", aa.Name())
	}
	if aa.StopCommand() != "exit" {
		t.Errorf("StopCommand() = %q, want 'exit'", aa.StopCommand())
	}

	// DefaultCallsign
	if aa.DefaultCallsign("claude-sonnet") != "claude" {
		t.Errorf("DefaultCallsign(claude) failed")
	}
	if aa.DefaultCallsign("gpt-4o") != "gpt" {
		t.Errorf("DefaultCallsign(gpt) failed")
	}
	if aa.DefaultCallsign("gemini-1.5") != "gemini" {
		t.Errorf("DefaultCallsign(other) failed")
	}

	// Mock agy help so tests do not depend on the CI runner having agy installed.
	resetHelpCache := func() {
		helpCacheMu.Lock()
		delete(helpCache, "agy")
		helpCacheMu.Unlock()
	}
	t.Cleanup(resetHelpCache)
	binDir := t.TempDir()
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte("#!/bin/sh\necho '--mode --sandbox --dangerously-skip-permissions'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	resetHelpCache()

	// BuildLaunchCommand
	cmd, _, err := aa.BuildLaunchCommand(LaunchOptions{Model: "gemini-pro", Effort: "high", ReadOnly: true})
	if err != nil {
		t.Fatalf("BuildLaunchCommand failed: %v", err)
	}
	cmdStr := strings.Join(cmd, " ")
	if !strings.Contains(cmdStr, "--model gemini-pro") || !strings.Contains(cmdStr, "--effort high") || !strings.Contains(cmdStr, "--mode plan --sandbox") {
		t.Errorf("unexpected command: %v", cmdStr)
	}
	if _, _, err := aa.BuildLaunchCommand(LaunchOptions{Effort: "extreme"}); err == nil {
		t.Fatal("expected invalid effort to fail")
	}

	cmd2, _, err := aa.BuildLaunchCommand(LaunchOptions{ReadOnly: false})
	if err != nil {
		t.Fatalf("BuildLaunchCommand (write) failed: %v", err)
	}
	cmdStr2 := strings.Join(cmd2, " ")
	if strings.Contains(cmdStr2, "--mode plan") {
		t.Errorf("did not expect plan mode")
	}
	if !strings.Contains(cmdStr2, "--mode accept-edits --dangerously-skip-permissions --sandbox") {
		t.Errorf("expected accept-edits with auto-approval and --sandbox when ReadOnly is false, got: %v", cmdStr2)
	}

	t.Run("flag gating without sandbox or mandatory flags", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte("#!/bin/sh\necho '--mode --dangerously-skip-permissions'\n"), 0755); err != nil {
			t.Fatal(err)
		}
		resetHelpCache()
		cmdNoSandbox, _, err := aa.BuildLaunchCommand(LaunchOptions{ReadOnly: false})
		if err != nil {
			t.Fatalf("expected write mode to succeed without optional --sandbox, got %v", err)
		}
		if strings.Contains(strings.Join(cmdNoSandbox, " "), "--sandbox") {
			t.Errorf("did not expect --sandbox when help omits it, got %v", cmdNoSandbox)
		}

		if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte("#!/bin/sh\necho '--mode'\n"), 0755); err != nil {
			t.Fatal(err)
		}
		resetHelpCache()
		if _, _, err := aa.BuildLaunchCommand(LaunchOptions{ReadOnly: false}); err == nil || !strings.Contains(err.Error(), "--dangerously-skip-permissions") {
			t.Fatalf("expected error when --dangerously-skip-permissions is missing, got %v", err)
		}

		if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte("#!/bin/sh\necho '--sandbox'\n"), 0755); err != nil {
			t.Fatal(err)
		}
		resetHelpCache()
		if _, _, err := aa.BuildLaunchCommand(LaunchOptions{ReadOnly: true}); err == nil || !strings.Contains(err.Error(), "--mode plan") {
			t.Fatalf("expected error when --mode is missing in read-only mode, got %v", err)
		}
	})

	// IsReady
	if !aa.IsReady("Antigravity CLI") || !aa.IsReady("Type a message") {
		t.Errorf("IsReady failed for agy")
	}
	if aa.IsReady("agy --model gemini") || aa.IsReady("other") {
		t.Errorf("IsReady should return false for other text")
	}

	// IsTurnFinished
	if !aa.IsTurnFinished("[ gemini over ]", "gemini", "") {
		t.Errorf("IsTurnFinished failed for gemini")
	}
}

func TestClaudeAgent(t *testing.T) {
	ca := &ClaudeAgent{}

	if ca.Name() != "claude" {
		t.Errorf("Name() = %q, want 'claude'", ca.Name())
	}
	if ca.DefaultCallsign("any") != "claude" {
		t.Errorf("DefaultCallsign = %q, want 'claude'", ca.DefaultCallsign("any"))
	}
	if ca.StopCommand() != "/exit" {
		t.Errorf("StopCommand() = %q, want '/exit'", ca.StopCommand())
	}

	// Mock claude help so tests do not depend on the CI runner having claude installed.
	resetHelpCache := func() {
		helpCacheMu.Lock()
		delete(helpCache, "claude")
		helpCacheMu.Unlock()
	}
	t.Cleanup(resetHelpCache)
	binDir := t.TempDir()
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	mockClaude := `#!/bin/sh
cat <<'HELP'
  --model <model>   alias ('opus', 'sonnet')
  --permission-mode <mode>
  --restricted
  --strict-mcp-config
HELP
`
	if err := os.WriteFile(filepath.Join(binDir, "claude"), []byte(mockClaude), 0755); err != nil {
		t.Fatal(err)
	}
	resetHelpCache()

	// BuildLaunchCommand
	cmd, env, err := ca.BuildLaunchCommand(LaunchOptions{Model: "opus", ReadOnly: true})
	if err != nil {
		t.Fatalf("BuildLaunchCommand failed: %v", err)
	}
	if env["CLAUDE_CODE_DISABLE_ALTERNATE_SCREEN"] != "1" {
		t.Errorf("expected the alternate screen to be disabled so replies stay in scrollback, got env %v", env)
	}
	cmdStr := strings.Join(cmd, " ")
	if !strings.Contains(cmdStr, "--model opus") {
		t.Errorf("unexpected command: %v", cmdStr)
	}
	if !strings.Contains(cmdStr, "--permission-mode plan --disallowed-tools Edit,Write,NotebookEdit,Bash") {
		t.Errorf("expected the mutating tools to be denied, got: %v", cmdStr)
	}

	cmd2, _, err := ca.BuildLaunchCommand(LaunchOptions{Model: "opus", ReadOnly: false})
	if err != nil {
		t.Fatalf("BuildLaunchCommand failed: %v", err)
	}
	cmdStr2 := strings.Join(cmd2, " ")
	if strings.Contains(cmdStr2, "--permission-mode plan") || strings.Contains(cmdStr2, "--disallowed-tools") || strings.Contains(cmdStr2, "--restricted") {
		t.Errorf("did not expect read-only hardening when ReadOnly is false, got: %v", cmdStr2)
	}
	if !strings.Contains(cmdStr2, "--permission-mode bypassPermissions") || !strings.Contains(cmdStr2, "--strict-mcp-config") {
		t.Errorf("expected --permission-mode bypassPermissions and --strict-mcp-config when ReadOnly is false, got: %v", cmdStr2)
	}

	t.Run("write mode fails closed without --permission-mode", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(binDir, "claude"), []byte("#!/bin/sh\necho '--strict-mcp-config'\n"), 0755); err != nil {
			t.Fatal(err)
		}
		resetHelpCache()
		if _, _, err := ca.BuildLaunchCommand(LaunchOptions{Model: "opus", ReadOnly: false}); err == nil || !strings.Contains(err.Error(), "--permission-mode") {
			t.Fatalf("expected error when --permission-mode is missing in write mode, got %v", err)
		}
		// Restore full mock for ListModels below.
		if err := os.WriteFile(filepath.Join(binDir, "claude"), []byte(mockClaude), 0755); err != nil {
			t.Fatal(err)
		}
		resetHelpCache()
	})

	// IsReady
	if !ca.IsReady("Welcome to Claude Code") || !ca.IsReady("Claude Code") {
		t.Errorf("IsReady failed for claude")
	}
	if ca.IsReady("other prompt") {
		t.Errorf("IsReady should return false")
	}
	if ca.IsReady("WARNING: Claude Code running in Bypass Permissions mode\n1. No, exit\n2. Yes, I accept") {
		t.Errorf("IsReady should return false while bypass permissions confirmation dialog is open")
	}
	if ca.IsReady("WARNING: Claude Code running in\n  Bypass Permissions mode\nYes, I accept\nWelcome to Claude Code") {
		t.Errorf("IsReady should require '? for shortcuts' after a wrapped dialog, not just the welcome banner")
	}
	if !ca.IsReady("WARNING: Claude Code running in\n  Bypass Permissions mode\nYes, I accept\nWelcome to Claude Code\n? for shortcuts") {
		t.Errorf("IsReady should return true once bypass permissions dialog is accepted and prompt is rendered")
	}

	// IsTurnFinished
	if !ca.IsTurnFinished("[ claude over ]", "claude", "") {
		t.Errorf("IsTurnFinished failed")
	}

	// ListModels
	models, err := ca.ListModels()
	if err != nil || len(models) == 0 {
		t.Fatalf("ListModels failed: %v", err)
	}
}

func TestCodexWaitsForFinalReply(t *testing.T) {
	c := &CodexAgent{}
	const sender = "gpt-6.3-astra"
	const preamble = `[ gemini over #d554 ]
• [ CQ gpt-6.3-astra -> gemini #d554 ]
  I'll trace the export reads.
  [ gpt-6.3-astra over #d554 ]
• Explored
  └ Read export.go
`
	// Both wait and the handshake check the id first, then ask the adapter
	// about activity with an empty id to allow untagged replies.
	if !protocol.IsTurnComplete(preamble, sender, "gemini", "d554") {
		t.Fatal("expected a complete envelope in the preamble")
	}
	busy := preamble + "• Working (9s • esc to interrupt)\n\n› Ask Codex to do anything\n"
	if c.IsTurnFinished(busy, sender, "") {
		t.Error("accepted a framed preamble while Codex was working")
	}
	if c.IsTurnFinished(preamble+"• Reading (10s • \x1b[1mEsc\x1b[0m to\n  interrupt)", sender, "d554") {
		t.Error("missed a styled, wrapped interrupt hint")
	}

	// Approval prompts in read-only mode replace the working hint with an
	// interactive cancel hint; keep waiting instead of accepting the preamble.
	approval := preamble + "Would you like to run the following command?\nPress enter to confirm or esc to cancel\n"
	if c.IsTurnFinished(approval, sender, "") {
		t.Error("accepted a framed preamble while Codex was waiting for approval")
	}

	// Text immediately after an interrupt hint on the same line must not be
	// treated as a line-anchored unbracketed closing marker.
	if c.IsTurnFinished("Press esc to interrupt "+sender+" over", sender, "") {
		t.Error("treated mid-line text after the hint as an unbracketed closer")
	}

	// A stale activity line in scrollback must not block a later answer.
	final := busy + `• [ CQ gpt-6.3-astra -> gemini #d554 ]
  Export reads from a snapshot.
  [ gpt-6.3-astra over #d554 ]
  Worked for 17s`
	if !c.IsTurnFinished(final, sender, "") {
		t.Fatal("missed the final reply")
	}
	if body, ok := protocol.ExtractLatestTurn(final, sender, "gemini", "d554"); !ok || body != "Export reads from a snapshot." {
		t.Errorf("got body %q, want the final answer only", body)
	}

	// In --no-alt-screen mode Codex usually erases the live hint when finishing.
	cleared := preamble + `• [ CQ gpt-6.3-astra -> gemini #d554 ]
  Export reads from a snapshot.
  [ gpt-6.3-astra over #d554 ]
  Worked for 17s`
	if !c.IsTurnFinished(cleared, sender, "") {
		t.Fatal("missed the final reply when the live hint was cleared")
	}
	if body, ok := protocol.ExtractLatestTurn(cleared, sender, "gemini", "d554"); !ok || body != "Export reads from a snapshot." {
		t.Errorf("got body %q, want the final answer only when hint cleared", body)
	}

	// Mentioning the hint inside the reply body (before the closer) must still complete.
	mentioningHint := `[ gemini over #d554 ]
• [ CQ gpt-6.3-astra -> gemini #d554 ]
  The adapter waits while esc to interrupt is shown below the closer.
  [ gpt-6.3-astra over #d554 ]`
	if !c.IsTurnFinished(mentioningHint, sender, "") {
		t.Error("blocked a finished reply that mentioned esc to interrupt in its body")
	}

	// Writable-mode multi-tool sequence with a framed progress update sharing the turn ID.
	writePreamble := `[ gemini over #e810 ]
• [ CQ gpt-6.3-astra -> gemini #e810 ]
  I'll patch the handler and run the test suite.
  [ gpt-6.3-astra over #e810 ]
• Edited handler.go (+12 -3)
• Ran go test ./...
• Working (14s • esc to interrupt)`
	if c.IsTurnFinished(writePreamble, sender, "") {
		t.Error("accepted writable progress update while Codex was still running tests")
	}
	writeFinal := writePreamble + `
• [ CQ gpt-6.3-astra -> gemini #e810 ]
  Updated handler.go and go test ./... passed.
  [ gpt-6.3-astra over #e810 ]
  Worked for 22s`
	if !c.IsTurnFinished(writeFinal, sender, "") {
		t.Fatal("missed writable final reply after framed progress update")
	}
	if body, ok := protocol.ExtractLatestTurn(writeFinal, sender, "gemini", "e810"); !ok || body != "Updated handler.go and go test ./... passed." {
		t.Errorf("got body %q, want writable final reply only", body)
	}
}

func TestCodexAgent(t *testing.T) {
	cda := &CodexAgent{}

	if cda.Name() != "codex" {
		t.Errorf("Name() = %q, want 'codex'", cda.Name())
	}
	if cda.DefaultCallsign("any") != "codex" {
		t.Errorf("DefaultCallsign = %q, want 'codex'", cda.DefaultCallsign("any"))
	}
	if cda.StopCommand() != "exit" {
		t.Errorf("StopCommand() = %q, want 'exit'", cda.StopCommand())
	}

	// BuildLaunchCommand
	cmd, _, err := cda.BuildLaunchCommand(LaunchOptions{Model: "gpt-6-astra", ReadOnly: true, Cwd: "/tmp/work"})
	if err != nil {
		t.Fatalf("BuildLaunchCommand failed: %v", err)
	}
	cmdStr := strings.Join(cmd, " ")
	if !strings.Contains(cmdStr, "--no-alt-screen") || !strings.Contains(cmdStr, "-m gpt-6-astra") || !strings.Contains(cmdStr, "-s read-only") || !strings.Contains(cmdStr, "-C /tmp/work") {
		t.Errorf("unexpected command: %v", cmdStr)
	}
	if !strings.Contains(cmdStr, "-a untrusted") && !strings.Contains(cmdStr, "-a on-request") {
		t.Errorf("expected sandbox escalation to require approval, got: %v", cmdStr)
	}

	cmdWrite, _, err := cda.BuildLaunchCommand(LaunchOptions{Model: "gpt-6-astra", ReadOnly: false, Cwd: "/tmp/work"})
	if err != nil {
		t.Fatalf("BuildLaunchCommand (write) failed: %v", err)
	}
	cmdWriteStr := strings.Join(cmdWrite, " ")
	if !strings.Contains(cmdWriteStr, "-s workspace-write -a never") || !strings.Contains(cmdWriteStr, "-C /tmp/work") {
		t.Errorf("expected workspace-write and -a never with -C in write mode, got: %v", cmdWriteStr)
	}
	if strings.Contains(cmdWriteStr, "-s read-only") {
		t.Errorf("did not expect read-only sandbox in write mode, got: %v", cmdWriteStr)
	}

	// IsReady
	if !cda.IsReady("Codex CLI") || !cda.IsReady("OpenAI") {
		t.Errorf("IsReady failed for codex")
	}
	if cda.IsReady("other") {
		t.Errorf("IsReady should return false")
	}
	if cda.IsReady("Trust this folder? Codex can read...") {
		t.Errorf("IsReady should return false during folder trust prompt")
	}
	if cda.IsReady("OpenAI Codex\nDo you trust the contents of this directory?\n› 1. Yes, continue\nPress enter to continue") {
		t.Errorf("IsReady should return false during directory trust prompt")
	}
	if cda.IsReady("OpenAI Codex\nmodel: loading\n› Ask Codex to do anything") {
		t.Errorf("IsReady should return false while model is loading")
	}
	if !cda.IsReady("OpenAI Codex\nDo you trust the contents of this directory?\n› 1. Yes, continue\nPress enter to continue\n╭───╮\n│ OpenAI Codex │\n│ model: gpt-6-astra │\n╰───╯\n› Ask Codex to do anything") {
		t.Errorf("IsReady should return true once trust is confirmed and input prompt is rendered")
	}

	// IsTurnFinished
	if !cda.IsTurnFinished("[ codex over ]", "codex", "") {
		t.Errorf("IsTurnFinished failed")
	}

	t.Run("BuildLaunchCommand propagates absolute CODEX_HOME", func(t *testing.T) {
		base := t.TempDir()
		origWd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(base); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chdir(origWd) })
		t.Setenv("CODEX_HOME", "custom-codex")
		_, env, err := cda.BuildLaunchCommand(LaunchOptions{Model: "gpt-6-astra", ReadOnly: false, Cwd: base})
		if err != nil {
			t.Fatalf("BuildLaunchCommand failed: %v", err)
		}
		want := filepath.Join(base, "custom-codex")
		if env["CODEX_HOME"] != want {
			t.Errorf("env[CODEX_HOME] = %q, want %q", env["CODEX_HOME"], want)
		}
	})

	// ListModels from CODEX_HOME/models_cache.json
	t.Run("ListModels reads visible models from cache", func(t *testing.T) {
		codexHome := t.TempDir()
		t.Setenv("CODEX_HOME", codexHome)
		cacheJSON := `{
			"models": [
				{"slug": "gpt-6.1-sol", "visibility": "list"},
				{"slug": "gpt-6-astra", "visibility": "list"},
				{"slug": "gpt-6-astra", "visibility": "list"},
				{"slug": "bad\u001b[31mslug", "visibility": "list"},
				{"slug": "trailing-newline\n", "visibility": "list"},
				{"slug": "codex-auto-review", "visibility": "hide"},
				{"slug": "", "visibility": "list"}
			]
		}`
		if err := os.WriteFile(filepath.Join(codexHome, "models_cache.json"), []byte(cacheJSON), 0644); err != nil {
			t.Fatalf("failed to write models_cache.json: %v", err)
		}
		models, err := cda.ListModels()
		if err != nil {
			t.Fatalf("ListModels failed: %v", err)
		}
		if len(models) != 2 || models[0] != "gpt-6-astra" || models[1] != "gpt-6.1-sol" {
			t.Fatalf("ListModels = %v, want [gpt-6-astra gpt-6.1-sol]", models)
		}
	})

	t.Run("ListModels falls back to HOME/.codex", func(t *testing.T) {
		homeDir := t.TempDir()
		t.Setenv("CODEX_HOME", "")
		t.Setenv("HOME", homeDir)
		t.Setenv("USERPROFILE", homeDir)
		dotCodex := filepath.Join(homeDir, ".codex")
		if err := os.MkdirAll(dotCodex, 0755); err != nil {
			t.Fatalf("MkdirAll failed: %v", err)
		}
		cacheJSON := `{"models": [{"slug": "gpt-6-astra"}]}`
		if err := os.WriteFile(filepath.Join(dotCodex, "models_cache.json"), []byte(cacheJSON), 0644); err != nil {
			t.Fatalf("failed to write models_cache.json: %v", err)
		}
		models, err := cda.ListModels()
		if err != nil || len(models) != 1 || models[0] != "gpt-6-astra" {
			t.Fatalf("ListModels = %v, %v; want [gpt-6-astra], nil", models, err)
		}
	})

	t.Run("ListModels preserves exact CODEX_HOME path and does not fall back to HOME", func(t *testing.T) {
		homeDir := t.TempDir()
		dotCodex := filepath.Join(homeDir, ".codex")
		if err := os.MkdirAll(dotCodex, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dotCodex, "models_cache.json"), []byte(`{"models": [{"slug": "home-fallback-model"}]}`), 0644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", homeDir)
		t.Setenv("USERPROFILE", homeDir)

		// Missing cache in explicitly configured CODEX_HOME must not silently read HOME/.codex
		missingCodexHome := filepath.Join(t.TempDir(), "custom-codex ")
		t.Setenv("CODEX_HOME", missingCodexHome)
		if _, err := cda.ListModels(); err == nil {
			t.Fatal("expected error when explicit CODEX_HOME has no models_cache.json")
		}

		// Populate the path with trailing space to verify exact path preservation
		if err := os.MkdirAll(missingCodexHome, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(missingCodexHome, "models_cache.json"), []byte(`{"models": [{"slug": "gpt-6-astra"}]}`), 0644); err != nil {
			t.Fatal(err)
		}
		models, err := cda.ListModels()
		if err != nil || len(models) != 1 || models[0] != "gpt-6-astra" {
			t.Fatalf("ListModels with trailing-space CODEX_HOME = %v, %v; want [gpt-6-astra], nil", models, err)
		}
	})

	t.Run("ListModels errors on missing, malformed, or empty cache", func(t *testing.T) {
		codexHome := t.TempDir()
		t.Setenv("CODEX_HOME", codexHome)
		if _, err := cda.ListModels(); err == nil {
			t.Fatal("expected error when models_cache.json is missing")
		}

		cachePath := filepath.Join(codexHome, "models_cache.json")
		if err := os.WriteFile(cachePath, []byte("not-json"), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := cda.ListModels(); err == nil {
			t.Fatal("expected error when models_cache.json is malformed")
		}

		if err := os.WriteFile(cachePath, []byte(`{"models":[{"slug":"hidden","visibility":"hide"}]}`), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := cda.ListModels(); err == nil {
			t.Fatal("expected error when models_cache.json has no listable models")
		}
	})
}

func TestAgentAvailableMethods(t *testing.T) {
	for _, name := range []string{"opencode", "agy", "claude", "codex"} {
		// Just ensure Available() executes without panic
		if a, ok := registry[name]; ok {
			_ = a.Available()
		}
	}

	// In an empty PATH environment, all should return false
	t.Setenv("PATH", t.TempDir())
	for _, name := range []string{"opencode", "agy", "claude", "codex"} {
		if a, ok := registry[name]; ok {
			if a.Available() {
				t.Errorf("expected Available() = false for %s in empty PATH", name)
			}
		}
	}
}

func TestOpenCodeListModels(t *testing.T) {
	if os.Getenv("CI") == "true" {
		t.Skip("skipping in CI: agent binary for opencode is missing")
	}
	oa := &OpenCodeAgent{}
	if !oa.Available() {
		t.Skip("opencode binary not available")
	}
	models, err := oa.ListModels()
	if err != nil {
		t.Skipf("opencode models is unavailable in this environment: %v", err)
	}
	if len(models) == 0 {
		t.Errorf("expected non-empty models list")
	}
}

func TestClaudeReadOnlyUsesAvailableHardening(t *testing.T) {
	ca := &ClaudeAgent{}
	if !ca.Available() {
		t.Skip("claude binary not available")
	}

	cmd, _, err := ca.BuildLaunchCommand(LaunchOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BuildLaunchCommand failed: %v", err)
	}
	cmdStr := strings.Join(cmd, " ")

	// The flags are added only when the installed CLI advertises them, so the
	// expectation follows the binary rather than a pinned version.
	for _, flag := range []string{"--restricted", "--strict-mcp-config"} {
		want := supportsFlag("claude", flag)
		if got := strings.Contains(cmdStr, flag); got != want {
			t.Errorf("%s present = %v, want %v (command: %s)", flag, got, want, cmdStr)
		}
	}
}

func TestClaudeListModelsReportsAliasesNotSnapshots(t *testing.T) {
	ca := &ClaudeAgent{}
	models, err := ca.ListModels()
	if err != nil {
		t.Fatalf("ListModels failed: %v", err)
	}

	seen := map[string]bool{}
	for _, m := range models {
		seen[m] = true
		// A dated model id pins a snapshot that goes stale; aliases do not.
		if strings.HasPrefix(m, "claude-3-") {
			t.Errorf("ListModels returned the superseded snapshot %q", m)
		}
	}
	for _, alias := range []string{"opus", "sonnet", "haiku"} {
		if !seen[alias] {
			t.Errorf("expected alias %q in %v", alias, models)
		}
	}
}
