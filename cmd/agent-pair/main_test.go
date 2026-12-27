package main

import (
	"bytes"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cpro/agent-pair/pkg/mux"
	"github.com/cpro/agent-pair/pkg/session"
)

func clearMuxEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"TMUX", "TMUX_PANE",
		"ZELLIJ", "ZELLIJ_PANE_ID",
		"HERDR_PANE_ID", "HERDR_SESSION",
		"WEZTERM_PANE", "WEZTERM_UNIX_SOCKET", "WEZTERM_EXECUTABLE",
	} {
		t.Setenv(key, "")
	}
}

func setupTestEnv(t *testing.T) string {
	t.Helper()
	tempDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", tempDir)
	t.Setenv("HOME", tempDir)
	clearMuxEnv(t)

	// Create mock binaries for tmux and opencode
	binDir := filepath.Join(tempDir, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}

	tmuxScript := `#!/bin/sh
cmd="$1"
shift
state_dir="$XDG_CACHE_HOME"
buf="$state_dir/tmux-buffer"
transcript="$state_dir/tmux-transcript"
case "$cmd" in
  split-window)
    printf '%s\n' "$*" > "$state_dir/tmux-split-args"
    echo "%42"
    ;;
  display-message)
    echo "%42"
    ;;
  capture-pane)
    echo "OpenCode Ask anything"
    if [ -f "$transcript" ]; then cat "$transcript"; fi
    ;;
  set-buffer)
    if [ "$AGENT_PAIR_MOCK_SEND_FAIL" = "1" ]; then exit 1; fi
    printf '%s\n' "$4" > "$buf"
    ;;
  load-buffer)
    if [ "$AGENT_PAIR_MOCK_SEND_FAIL" = "1" ]; then exit 1; fi
    cat > "$buf"
    ;;
  paste-buffer)
    # A real pane echoes what was pasted into it.
    if [ -f "$buf" ]; then cat "$buf" >> "$transcript"; fi
    ;;
  send-keys)
    # Enter submits: the follower answers, quoting the turn id and callsigns it was given.
    if [ "$AGENT_PAIR_MOCK_SKIP_ACK" = "1" ]; then exit 0; fi
    header=$(grep -m1 '\[ CQ ' "$buf" || true)
    id=$(printf '%s\n' "$header" | sed -n 's/.*#\([0-9a-zA-Z]*\) \].*/\1/p')
    leader=$(printf '%s\n' "$header" | sed -n 's/.*\[ CQ \([^ ]*\) -> \([^ ]*\).*/\1/p')
    follower=$(printf '%s\n' "$header" | sed -n 's/.*\[ CQ \([^ ]*\) -> \([^ ]*\).*/\2/p')
    [ -n "$leader" ] || leader="gemini"
    [ -n "$follower" ] || follower="muse"
    if [ -n "$id" ]; then
      printf '[ CQ %s -> %s #%s ]\nresponse\n[ %s over #%s ]\n' "$follower" "$leader" "$id" "$follower" "$id" >> "$transcript"
    else
      printf '[ CQ %s -> %s ]\nresponse\n[ %s over ]\n' "$follower" "$leader" "$follower" >> "$transcript"
    fi
    ;;
  kill-pane)
    echo "$*" > "$XDG_CACHE_HOME/tmux-killed"
    ;;
  *)
    exit 0
    ;;
esac
`
	if err := os.WriteFile(filepath.Join(binDir, "tmux"), []byte(tmuxScript), 0755); err != nil {
		t.Fatalf("failed to write mock tmux: %v", err)
	}

	opencodeScript := `#!/bin/sh
if [ "$1" = "--help" ]; then
  echo "-m --agent --auto --pure"
  exit 0
fi
if [ "$1" = "models" ]; then
  echo "opencode/mock-model-1"
  echo "opencode/mock-model-2"
  exit 0
fi
exit 0
`
	if err := os.WriteFile(filepath.Join(binDir, "opencode"), []byte(opencodeScript), 0755); err != nil {
		t.Fatalf("failed to write mock opencode: %v", err)
	}

	agyScript := `#!/bin/sh
if [ "$1" = "models" ]; then
  echo "gemini-flash"
  exit 0
fi
exit 0
`
	if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte(agyScript), 0755); err != nil {
		t.Fatalf("failed to write mock agy: %v", err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "codex"), []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatalf("failed to write mock codex: %v", err)
	}
	codexCacheDir := filepath.Join(tempDir, ".codex")
	if err := os.MkdirAll(codexCacheDir, 0755); err != nil {
		t.Fatalf("failed to create mock .codex dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(codexCacheDir, "models_cache.json"), []byte(`{"models":[{"slug":"gpt-6-astra","visibility":"list"}]}`), 0644); err != nil {
		t.Fatalf("failed to write mock codex models_cache.json: %v", err)
	}
	t.Setenv("CODEX_HOME", codexCacheDir)

	// The claude adapter reads model aliases and hardening-flag support out of
	// the CLI's own --help, so the mock answers --help the way the real one does.
	claudeScript := `#!/bin/sh
if [ "$1" = "--help" ]; then
  cat <<'HELP'
Usage: claude [options] [command] [prompt]

Options:
  --model <model>                       Model for the current session. Provide
                                        an alias for the latest model (e.g.
                                        'fable', 'opus', or 'sonnet') or a
                                        model's full name (e.g.
                                        'claude-fable-5').
  --restricted                          Restricted mode.
  --strict-mcp-config                   Only use MCP servers from --mcp-config.
HELP
  exit 0
fi
exit 0
`
	if err := os.WriteFile(filepath.Join(binDir, "claude"), []byte(claudeScript), 0755); err != nil {
		t.Fatalf("failed to write mock claude: %v", err)
	}

	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TMUX", "/tmp/tmux-mock/default,1,0")
	// Pin a leader pane id so session scoping does not change when a test calls
	// os.Chdir (CI runners have no TMUX_PANE set).
	t.Setenv("TMUX_PANE", "%1")
	t.Setenv("AGENT_PAIR_MOCK_SEND_FAIL", "0")
	t.Setenv("AGENT_PAIR_MOCK_SKIP_ACK", "0")
	t.Setenv("AGENT_PAIR_LEADER", "agy")
	return tempDir
}

func TestResolveReadOnly(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		wantRO      bool
		wantErrPart string
	}{
		{name: "defaults to read-only", args: nil, wantRO: true},
		{name: "explicit --write", args: []string{"--write"}, wantRO: false},
		{name: "explicit --write=false", args: []string{"--write=false"}, wantRO: true},
		{name: "explicit --read-only=false", args: []string{"--read-only=false"}, wantRO: false},
		{name: "matching --read-only=false --write", args: []string{"--read-only=false", "--write"}, wantRO: false},
		{name: "matching --read-only=true --write=false", args: []string{"--read-only=true", "--write=false"}, wantRO: true},
		{name: "conflicting --read-only --write", args: []string{"--read-only", "--write"}, wantErrPart: "conflicting flags"},
		{name: "conflicting --write --read-only", args: []string{"--write", "--read-only"}, wantErrPart: "conflicting flags"},
		{name: "conflicting --read-only=false --write=false", args: []string{"--read-only=false", "--write=false"}, wantErrPart: "conflicting flags"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := flag.NewFlagSet("start", flag.ContinueOnError)
			readOnly := fs.Bool("read-only", true, "")
			writeMode := fs.Bool("write", false, "")
			if err := fs.Parse(tt.args); err != nil {
				t.Fatalf("Parse failed: %v", err)
			}
			got, err := resolveReadOnly(fs, *readOnly, *writeMode)
			if tt.wantErrPart != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErrPart) {
					t.Fatalf("got err %v, want error containing %q", err, tt.wantErrPart)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.wantRO {
				t.Errorf("resolveReadOnly() = %v, want %v", got, tt.wantRO)
			}
		})
	}
}

func TestReadMessageFromArgsOrStdin(t *testing.T) {
	t.Run("from args", func(t *testing.T) {
		msg, err := readMessageFromArgsOrStdin([]string{"hello", "world", "pair"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if msg != "hello world pair" {
			t.Errorf("got %q, want 'hello world pair'", msg)
		}
	})

	t.Run("from pipe stdin", func(t *testing.T) {
		oldStdin := os.Stdin
		defer func() { os.Stdin = oldStdin }()

		r, w, err := os.Pipe()
		if err != nil {
			t.Fatalf("os.Pipe failed: %v", err)
		}
		w.WriteString("piped message test")
		w.Close()
		os.Stdin = r

		msg, err := readMessageFromArgsOrStdin(nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if msg != "piped message test" {
			t.Errorf("got %q, want 'piped message test'", msg)
		}
	})

	t.Run("empty pipe stdin", func(t *testing.T) {
		oldStdin := os.Stdin
		defer func() { os.Stdin = oldStdin }()

		r, w, err := os.Pipe()
		if err != nil {
			t.Fatalf("os.Pipe failed: %v", err)
		}
		w.Close()
		os.Stdin = r

		msg, err := readMessageFromArgsOrStdin(nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if msg != "" {
			t.Errorf("got %q, want ''", msg)
		}
	})
}

func TestResolveLeader(t *testing.T) {
	setupTestEnv(t)
	for _, key := range []string{"CODEX_SESSION_ID", "CODEX_THREAD_ID", "CLAUDECODE", "OPENCODE", "ANTIGRAVITY_AGENT", "ANTIGRAVITY_CONVERSATION_ID", "AGY_SESSION_ID", "ANTIGRAVITY_SESSION_ID"} {
		t.Setenv(key, "")
	}

	t.Setenv("AGENT_PAIR_LEADER", "agy")
	leader, err := resolveLeader("auto")
	if err != nil {
		t.Fatalf("resolveLeader(auto) returned error: %v", err)
	}
	if leader.Name() != "agy" {
		t.Errorf("leader = %q, want agy", leader.Name())
	}

	t.Setenv("AGENT_PAIR_LEADER", "")
	t.Setenv("CODEX_SESSION_ID", "session-1")
	leader, err = resolveLeader("auto")
	if err != nil || leader.Name() != "codex" {
		t.Fatalf("runtime Codex detection = %v, %v", leader, err)
	}

	t.Setenv("CLAUDECODE", "1")
	if _, err := resolveLeader("auto"); err == nil || !strings.Contains(err.Error(), "ambiguous leader environment") {
		t.Fatalf("expected ambiguous environment error, got %v", err)
	}

	t.Setenv("CODEX_SESSION_ID", "")
	t.Setenv("CLAUDECODE", "")
	t.Setenv("ANTIGRAVITY_AGENT", "1")
	leader, err = resolveLeader("auto")
	if err != nil || leader.Name() != "agy" {
		t.Fatalf("runtime Antigravity detection = %v, %v", leader, err)
	}

	t.Setenv("ANTIGRAVITY_AGENT", "")
	if _, err := resolveLeader("auto"); err == nil {
		t.Fatal("resolveLeader(auto) succeeded without a detectable leader")
	}
}

func TestLeaderModelFromEnv(t *testing.T) {
	t.Setenv("AGENT_PAIR_LEADER_MODEL", "")
	t.Setenv("GEMINI_MODEL", "gemini-3.8-flash")
	if got := leaderModelFromEnv("agy"); got != "gemini-3.8-flash" {
		t.Errorf("leaderModelFromEnv(agy) = %q", got)
	}
	t.Setenv("AGENT_PAIR_LEADER_MODEL", "override")
	if got := leaderModelFromEnv("codex"); got != "override" {
		t.Errorf("leader model override = %q", got)
	}
}

func TestPrintUsage(t *testing.T) {
	oldStdout := os.Stdout
	defer func() { os.Stdout = oldStdout }()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe failed: %v", err)
	}
	os.Stdout = w

	printUsage()
	w.Close()

	var buf bytes.Buffer
	io.Copy(&buf, r)
	out := buf.String()

	if !strings.Contains(out, "agent-pair: Multi-Agent Pair Programming CLI") {
		t.Errorf("usage output missing title")
	}
	if !strings.Contains(out, "COMMANDS:") || !strings.Contains(out, "start") {
		t.Errorf("usage output missing commands")
	}
	if !strings.Contains(out, "wezterm") {
		t.Errorf("usage output missing wezterm")
	}
}

func TestRunModels(t *testing.T) {
	setupTestEnv(t)

	// Default agent (claude)
	if err := runModels(nil); err != nil {
		t.Fatalf("runModels(nil) failed: %v", err)
	}

	// Explicit agents
	for _, name := range []string{"claude", "opencode", "codex", "agy"} {
		t.Run(name, func(t *testing.T) {
			if err := runModels([]string{name}); err != nil {
				t.Fatalf("runModels(%s) failed: %v", name, err)
			}
		})
	}

	// Unknown agent
	if err := runModels([]string{"unknown-agent"}); err == nil {
		t.Errorf("expected error for unknown agent")
	}
}

func TestRunStatus(t *testing.T) {
	setupTestEnv(t)

	// When no session exists
	if err := runStatus(nil); err == nil || !strings.Contains(err.Error(), "no active pair session") {
		t.Errorf("expected no active pair session error, got %v", err)
	}

	// Save active session
	sess := &session.Session{
		ID:      "pair-test-1",
		MuxName: "tmux",
		PaneHandle: &mux.PaneHandle{
			MuxName: "tmux",
			PaneID:  "%42",
		},
		LeaderAgent:      "agy",
		LeaderCallsign:   "gemini",
		FollowerAgent:    "opencode",
		FollowerCallsign: "muse",
		FollowerModel:    "opencode/muse-spark-1.3",
		Cwd:              "/tmp/test",
		ReadOnly:         true,
		CreatedAt:        time.Now().Add(-10 * time.Second),
	}
	if err := session.Save(sess); err != nil {
		t.Fatalf("session.Save failed: %v", err)
	}

	if err := runStatus(nil); err != nil {
		t.Fatalf("runStatus failed: %v", err)
	}

	// With unknown mux in session
	sess.MuxName = "unknown-mux"
	_ = session.Save(sess)
	if err := runStatus(nil); err == nil || !strings.Contains(err.Error(), "unknown multiplexer") {
		t.Errorf("expected unknown multiplexer error, got %v", err)
	}
}

func TestRunSend(t *testing.T) {
	setupTestEnv(t)

	// No message provided
	if err := runSend(nil); err == nil {
		t.Errorf("expected error when no message provided")
	}

	// No session exists
	if err := runSend([]string{"hello"}); err == nil || !strings.Contains(err.Error(), "no active pair session") {
		t.Errorf("expected no active pair session error, got %v", err)
	}

	// Valid session
	sess := &session.Session{
		ID:      "pair-test-1",
		MuxName: "tmux",
		PaneHandle: &mux.PaneHandle{
			MuxName: "tmux",
			PaneID:  "%42",
		},
		LeaderAgent:      "agy",
		LeaderCallsign:   "gemini",
		FollowerAgent:    "opencode",
		FollowerCallsign: "muse",
		FollowerModel:    "opencode/muse-spark-1.3",
		Cwd:              "/tmp/test",
		CreatedAt:        time.Now(),
	}
	if err := session.Save(sess); err != nil {
		t.Fatalf("session.Save failed: %v", err)
	}

	if err := runSend([]string{"hello", "world"}); err != nil {
		t.Fatalf("runSend failed: %v", err)
	}
}

func TestRunWait(t *testing.T) {
	tempDir := setupTestEnv(t)

	// No session
	if err := runWait([]string{"-timeout", "1"}); err == nil || !strings.Contains(err.Error(), "no active pair session") {
		t.Errorf("expected no active session error, got %v", err)
	}

	// Valid session with immediate response from mock tmux
	sess := &session.Session{
		ID:      "pair-test-1",
		MuxName: "tmux",
		PaneHandle: &mux.PaneHandle{
			MuxName: "tmux",
			PaneID:  "%42",
		},
		LeaderAgent:      "agy",
		LeaderCallsign:   "gemini",
		FollowerAgent:    "opencode",
		FollowerCallsign: "muse",
		FollowerModel:    "opencode/muse-spark-1.3",
		Cwd:              "/tmp/test",
		CreatedAt:        time.Now(),
	}
	if err := session.Save(sess); err != nil {
		t.Fatalf("session.Save failed: %v", err)
	}
	// Seed a reply that predates this turn: `wait` without a preceding `send`
	// falls back to the scrollback watermark, so an unanswered turn must not
	// look complete.
	if err := os.WriteFile(filepath.Join(tempDir, "tmux-transcript"),
		[]byte("[ CQ muse -> gemini ]\nearlier reply\n[ muse over ]\n"), 0644); err != nil {
		t.Fatalf("failed to seed mock transcript: %v", err)
	}

	// Wait with extraction
	if err := runWait([]string{"-timeout", "2"}); err != nil {
		t.Fatalf("runWait failed: %v", err)
	}

	// Wait with raw flag
	if err := runWait([]string{"-timeout", "2", "-raw"}); err != nil {
		t.Fatalf("runWait -raw failed: %v", err)
	}
}

func TestRunWaitRejectsReplyMissingItsBeginning(t *testing.T) {
	tempDir := setupTestEnv(t)

	sess := &session.Session{
		ID:               "pair-test-truncated",
		MuxName:          "tmux",
		PaneHandle:       &mux.PaneHandle{MuxName: "tmux", PaneID: "%42"},
		LeaderAgent:      "agy",
		LeaderCallsign:   "gemini",
		FollowerAgent:    "opencode",
		FollowerCallsign: "muse",
		TurnID:           "beef",
		CreatedAt:        time.Now(),
	}
	if err := session.Save(sess); err != nil {
		t.Fatalf("session.Save failed: %v", err)
	}
	// Only the tail of the reply fits in the capture: no prompt echo, no header.
	if err := os.WriteFile(filepath.Join(tempDir, "tmux-transcript"),
		[]byte("E. Risks.\nF. Questions.\n[ muse over #beef ]\n"), 0644); err != nil {
		t.Fatalf("failed to seed mock transcript: %v", err)
	}

	err := runWait([]string{"-timeout", "2"})
	if err == nil || !strings.Contains(err.Error(), "beginning is missing") {
		t.Fatalf("expected a truncated reply to be refused, got %v", err)
	}

	// -raw prints the capture as it is, without a synthesized header, so it
	// is not refused.
	if err := runWait([]string{"-timeout", "2", "-raw"}); err != nil {
		t.Fatalf("runWait -raw failed: %v", err)
	}
}

func TestRunWaitAcceptsHeaderWithoutID(t *testing.T) {
	tempDir := setupTestEnv(t)

	sess := &session.Session{
		ID:               "pair-test-untagged-header",
		MuxName:          "tmux",
		PaneHandle:       &mux.PaneHandle{MuxName: "tmux", PaneID: "%42"},
		LeaderAgent:      "agy",
		LeaderCallsign:   "gemini",
		FollowerAgent:    "opencode",
		FollowerCallsign: "muse",
		TurnID:           "beef",
		CreatedAt:        time.Now(),
	}
	if err := session.Save(sess); err != nil {
		t.Fatalf("session.Save failed: %v", err)
	}
	// The prompt echo scrolled off and the follower dropped the id from its
	// header, but the whole reply is on screen.
	if err := os.WriteFile(filepath.Join(tempDir, "tmux-transcript"),
		[]byte("[ CQ muse -> gemini ]\nwhole reply\n[ muse over #beef ]\n"), 0644); err != nil {
		t.Fatalf("failed to seed mock transcript: %v", err)
	}

	if err := runWait([]string{"-timeout", "2"}); err != nil {
		t.Fatalf("expected a whole reply with an untagged header to be accepted, got %v", err)
	}
}

func TestRunTurn(t *testing.T) {
	setupTestEnv(t)

	// No message error
	if err := runTurn(nil); err == nil {
		t.Errorf("expected error when no message in runTurn")
	}

	// Valid session
	sess := &session.Session{
		ID:      "pair-test-1",
		MuxName: "tmux",
		PaneHandle: &mux.PaneHandle{
			MuxName: "tmux",
			PaneID:  "%42",
		},
		LeaderAgent:      "agy",
		LeaderCallsign:   "gemini",
		FollowerAgent:    "opencode",
		FollowerCallsign: "muse",
		FollowerModel:    "opencode/muse-spark-1.3",
		Cwd:              "/tmp/test",
		CreatedAt:        time.Now(),
	}
	if err := session.Save(sess); err != nil {
		t.Fatalf("session.Save failed: %v", err)
	}

	if err := runTurn([]string{"What", "is", "the", "plan?"}); err != nil {
		t.Fatalf("runTurn failed: %v", err)
	}
}

func TestRunStop(t *testing.T) {
	setupTestEnv(t)

	// No session
	if err := runStop(nil); err == nil || !strings.Contains(err.Error(), "no active pair session") {
		t.Errorf("expected no active session error, got %v", err)
	}

	// Valid session
	sess := &session.Session{
		ID:      "pair-test-1",
		MuxName: "tmux",
		PaneHandle: &mux.PaneHandle{
			MuxName: "tmux",
			PaneID:  "%42",
		},
		LeaderAgent:      "agy",
		LeaderCallsign:   "gemini",
		FollowerAgent:    "opencode",
		FollowerCallsign: "muse",
		FollowerModel:    "opencode/muse-spark-1.3",
		Cwd:              "/tmp/test",
		CreatedAt:        time.Now(),
	}
	if err := session.Save(sess); err != nil {
		t.Fatalf("session.Save failed: %v", err)
	}

	if err := runStop(nil); err != nil {
		t.Fatalf("runStop failed: %v", err)
	}

	if session.Exists() {
		t.Errorf("expected session to be cleared after runStop")
	}

	// Second stop should fail because session is cleared
	if err := runStop(nil); err == nil {
		t.Errorf("expected second runStop to fail")
	}
}

func TestRunStart(t *testing.T) {
	setupTestEnv(t)

	// Test validation errors
	t.Run("unknown multiplexer", func(t *testing.T) {
		err := runStart([]string{"-mux", "nonexistent"})
		if err == nil || !strings.Contains(err.Error(), "unknown multiplexer") {
			t.Errorf("expected unknown multiplexer error, got %v", err)
		}
	})

	t.Run("unknown follower", func(t *testing.T) {
		err := runStart([]string{"-follower", "nonexistent"})
		if err == nil || !strings.Contains(err.Error(), "unknown agent") {
			t.Errorf("expected unknown agent error, got %v", err)
		}
	})

	t.Run("unknown leader", func(t *testing.T) {
		err := runStart([]string{"-leader", "nonexistent"})
		if err == nil || !strings.Contains(err.Error(), "unknown agent") {
			t.Errorf("expected unknown agent error, got %v", err)
		}
	})

	t.Run("successful start with mock", func(t *testing.T) {
		err := runStart([]string{
			"-mux", "tmux",
			"-follower", "opencode",
			"-model", "opencode/mock-model-1",
			"-leader", "agy",
			"-timeout", "5",
			"-leader-callsign", "gemini",
			"-follower-callsign", "muse",
		})
		if err != nil {
			t.Fatalf("runStart failed: %v", err)
		}

		if !session.Exists() {
			t.Fatalf("expected session to exist after start")
		}
		started, err := session.Load()
		if err != nil {
			t.Fatalf("failed to reload started session: %v", err)
		}
		if started.ResponseBaseline != 1 {
			t.Fatalf("bootstrap response baseline = %d, want 1", started.ResponseBaseline)
		}

		// Existing session without --force should fail
		err2 := runStart([]string{"-mux", "tmux"})
		if err2 == nil || !strings.Contains(err2.Error(), "an active session already exists") {
			t.Errorf("expected 'an active session already exists' error, got %v", err2)
		}

		// Existing session WITH --force and --write (and relative --cwd) should succeed,
		// normalize Cwd to an absolute path, and transmit the writable bootstrap prompt.
		relSubdir := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "subproject")
		if err := os.MkdirAll(relSubdir, 0755); err != nil {
			t.Fatalf("failed to create subdir: %v", err)
		}
		origWd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(os.Getenv("XDG_CACHE_HOME")); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chdir(origWd) }()

		err3 := runStart([]string{"-mux", "tmux", "-force", "-timeout", "5",
			"-follower", "opencode", "-model", "opencode/mock-model-1", "-write", "-cwd", "subproject"})
		if err3 != nil {
			t.Errorf("expected --force with --write to succeed, got %v", err3)
		}
		if _, err := os.Stat(filepath.Join(os.Getenv("XDG_CACHE_HOME"), "tmux-killed")); err != nil {
			t.Errorf("expected --force to close the previous pane: %v", err)
		}
		writableSess, err := session.Load()
		if err != nil {
			t.Fatalf("failed to load writable session: %v", err)
		}
		if writableSess.ReadOnly {
			t.Errorf("expected ReadOnly=false when started with --write")
		}
		if !filepath.IsAbs(writableSess.Cwd) || writableSess.Cwd != relSubdir {
			t.Errorf("expected normalized absolute Cwd %q, got %q", relSubdir, writableSess.Cwd)
		}
		transcriptBytes, err := os.ReadFile(filepath.Join(os.Getenv("XDG_CACHE_HOME"), "tmux-transcript"))
		if err != nil {
			t.Fatalf("failed to read tmux transcript: %v", err)
		}
		if !strings.Contains(string(transcriptBytes), "WRITE-ENABLED permissions with auto-approval") {
			t.Errorf("expected writable bootstrap prompt in transcript, got:\n%s", string(transcriptBytes))
		}
		if writableSess.ResponseBaseline < 1 {
			t.Errorf("expected ResponseBaseline >= 1 after writable ACK, got %d", writableSess.ResponseBaseline)
		}
		splitArgsBytes, err := os.ReadFile(filepath.Join(os.Getenv("XDG_CACHE_HOME"), "tmux-split-args"))
		if err != nil {
			t.Fatalf("failed to read tmux split args: %v", err)
		}
		splitArgs := string(splitArgsBytes)
		if !strings.Contains(splitArgs, "-c "+relSubdir) || !strings.Contains(splitArgs, "--auto") {
			t.Errorf("expected split-window to pass absolute cwd %q and --auto, got: %q", relSubdir, splitArgs)
		}

		// Invalid --cwd (missing path or regular file) with --force must fail
		// before killing the existing session pane.
		killRecord := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "tmux-killed")
		_ = os.Remove(killRecord)
		missingErr := runStart([]string{"-mux", "tmux", "-force", "-follower", "opencode",
			"-model", "opencode/mock-model-1", "-cwd", "does-not-exist"})
		if missingErr == nil || !strings.Contains(missingErr.Error(), "invalid --cwd") {
			t.Errorf("expected invalid --cwd error for missing dir, got %v", missingErr)
		}
		if _, err := os.Stat(killRecord); err == nil {
			t.Errorf("expected --force with missing --cwd not to kill the existing pane")
		}

		regularFile := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "not-a-dir.txt")
		if err := os.WriteFile(regularFile, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
		fileErr := runStart([]string{"-mux", "tmux", "-force", "-follower", "opencode",
			"-model", "opencode/mock-model-1", "-cwd", regularFile})
		if fileErr == nil || !strings.Contains(fileErr.Error(), "not a directory") {
			t.Errorf("expected not a directory error for file --cwd, got %v", fileErr)
		}
		if _, err := os.Stat(killRecord); err == nil {
			t.Errorf("expected --force with file --cwd not to kill the existing pane")
		}
	})

	t.Run("rejects spaced boolean args and trailing positionals", func(t *testing.T) {
		killRecord := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "tmux-killed")
		_ = os.Remove(killRecord)
		for _, tc := range []struct {
			name string
			args []string
		}{
			{name: "spaced --write false", args: []string{"-mux", "tmux", "-force", "--write", "false", "--read-only"}},
			{name: "trailing positional", args: []string{"-mux", "tmux", "-force", "extra-arg"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				err := runStart(tc.args)
				if err == nil || !strings.Contains(err.Error(), "unexpected positional arguments") || !strings.Contains(err.Error(), "=") {
					t.Fatalf("got err %v, want positional-arg error explaining '=' syntax", err)
				}
				if _, statErr := os.Stat(killRecord); statErr == nil {
					t.Errorf("expected rejected args not to kill the existing pane")
				}
			})
		}
	})

	t.Run("write-mode startup fails when ACK is missing", func(t *testing.T) {
		t.Setenv("AGENT_PAIR_MOCK_SKIP_ACK", "1")
		err := runStart([]string{"-mux", "tmux", "-force", "-leader", "agy", "-follower", "opencode",
			"-model", "opencode/mock-model-1", "-write", "-timeout", "2"})
		if err == nil || !strings.Contains(err.Error(), "did not acknowledge") {
			t.Fatalf("expected missing ACK error in write mode, got %v", err)
		}
		if session.Exists() {
			t.Fatal("missing write-mode ACK left session metadata behind")
		}
	})

	t.Run("startup failure cleans pane and session", func(t *testing.T) {
		if err := session.Clear(); err != nil {
			t.Fatalf("failed to clear prior test session: %v", err)
		}
		killRecord := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "tmux-killed")
		_ = os.Remove(killRecord)
		t.Setenv("AGENT_PAIR_MOCK_SEND_FAIL", "1")

		err := runStart([]string{"-mux", "tmux", "-leader", "agy", "-follower", "opencode",
			"-model", "opencode/mock-model-1", "-timeout", "2"})
		if err == nil || !strings.Contains(err.Error(), "failed to send bootstrap prompt") {
			t.Fatalf("expected bootstrap send failure, got %v", err)
		}
		if session.Exists() {
			t.Fatal("startup failure left session metadata behind")
		}
		if _, err := os.Stat(killRecord); err != nil {
			t.Fatalf("startup failure did not close the pane: %v", err)
		}
	})
}

func TestRunStartWezTermLifecycle(t *testing.T) {
	tempDir := setupTestEnv(t)
	clearMuxEnv(t)

	binDir := filepath.Join(tempDir, "bin")
	stateFile := filepath.Join(tempDir, "wezterm-panes.json")
	transcript := filepath.Join(tempDir, "wezterm-transcript")
	buf := filepath.Join(tempDir, "wezterm-buf")
	killed := filepath.Join(tempDir, "wezterm-killed")
	if err := os.WriteFile(stateFile, []byte(`[{"pane_id":0}]`), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	weztermScript := `#!/bin/sh
state='` + stateFile + `'
transcript='` + transcript + `'
buf='` + buf + `'
killed='` + killed + `'
case "$3" in
  list)
    cat "$state"
    ;;
  split-pane)
    echo '[{"pane_id":0},{"pane_id":11}]' > "$state"
    echo "11"
    ;;
  get-text)
    echo "OpenCode Ask anything"
    if [ -f "$transcript" ]; then cat "$transcript"; fi
    ;;
  send-text)
    if [ "$AGENT_PAIR_MOCK_SEND_FAIL" = "1" ]; then
      echo "send failed" >&2
      exit 1
    fi
    if [ "$6" = "--no-paste" ]; then
      id=$(sed -n 's/.*\[ CQ [^ ]* -> [^ ]* #\([0-9a-zA-Z]*\) \].*/\1/p' "$buf" | head -n1)
      if [ -n "$id" ]; then
        printf '[ CQ muse -> gemini #%s ]\nresponse from wezterm\n[ muse over #%s ]\n' "$id" "$id" >> "$transcript"
      fi
    else
      cat > "$buf"
      cat "$buf" >> "$transcript"
    fi
    ;;
  kill-pane)
    echo "$*" > "$killed"
    echo '[{"pane_id":0}]' > "$state"
    ;;
esac
`
	if err := os.WriteFile(filepath.Join(binDir, "wezterm"), []byte(weztermScript), 0755); err != nil {
		t.Fatalf("failed to write mock wezterm: %v", err)
	}

	t.Setenv("WEZTERM_PANE", "0")
	t.Setenv("WEZTERM_UNIX_SOCKET", filepath.Join(tempDir, "gui-sock-42"))

	// Auto-detection selects native WezTerm and runs start -> status -> turn -> stop.
	if err := runStart([]string{
		"-mux", "auto",
		"-follower", "opencode",
		"-model", "opencode/mock-model-1",
		"-leader", "agy",
		"-timeout", "5",
		"-leader-callsign", "gemini",
		"-follower-callsign", "muse",
	}); err != nil {
		t.Fatalf("runStart with auto wezterm failed: %v", err)
	}

	sess, err := session.Load()
	if err != nil {
		t.Fatalf("session.Load failed: %v", err)
	}
	if sess.MuxName != "wezterm" || sess.PaneHandle.PaneID != "11" {
		t.Fatalf("unexpected session: %+v (handle %+v)", sess, sess.PaneHandle)
	}
	if err := runStatus(nil); err != nil {
		t.Fatalf("runStatus failed: %v", err)
	}
	if err := runTurn([]string{"hello", "wezterm"}); err != nil {
		t.Fatalf("runTurn failed: %v", err)
	}
	if err := runStop(nil); err != nil {
		t.Fatalf("runStop failed: %v", err)
	}
	if session.Exists() {
		t.Fatal("expected session cleared after stop")
	}
	if _, err := os.Stat(killed); err != nil {
		t.Fatalf("expected WezTerm pane to be killed on stop: %v", err)
	}

	// Startup failure cleans up the newly created WezTerm pane and session metadata.
	_ = os.Remove(killed)
	_ = os.Remove(transcript)
	t.Setenv("AGENT_PAIR_MOCK_SEND_FAIL", "1")
	err = runStart([]string{
		"-mux", "wezterm",
		"-follower", "opencode",
		"-model", "opencode/mock-model-1",
		"-leader", "agy",
		"-timeout", "2",
	})
	if err == nil || !strings.Contains(err.Error(), "failed to send bootstrap prompt") {
		t.Fatalf("expected bootstrap send failure, got %v", err)
	}
	if session.Exists() {
		t.Fatal("startup failure left WezTerm session metadata behind")
	}
	if _, err := os.Stat(killed); err != nil {
		t.Fatalf("startup failure did not close the WezTerm pane: %v", err)
	}

	// Unreachable WezTerm instance retains session metadata instead of clearing it.
	if err := session.Save(&session.Session{
		ID:               "pair-unreachable",
		MuxName:          "wezterm",
		PaneHandle:       &mux.PaneHandle{MuxName: "wezterm", PaneID: "11", SessionName: filepath.Join(tempDir, "gui-sock-42")},
		LeaderAgent:      "agy",
		LeaderCallsign:   "gemini",
		FollowerAgent:    "opencode",
		FollowerCallsign: "muse",
	}); err != nil {
		t.Fatalf("session.Save failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "wezterm"), []byte("#!/bin/sh\necho 'connection refused' >&2\nexit 1\n"), 0755); err != nil {
		t.Fatalf("failed to write failing mock wezterm: %v", err)
	}
	if _, err := loadActiveSession(); err == nil || !strings.Contains(err.Error(), "failed to check follower pane") {
		t.Fatalf("expected pane check error on unreachable server, got %v", err)
	}
	if !session.Exists() {
		t.Fatal("unreachable WezTerm server erroneously cleared session metadata")
	}
}

func TestMainProcessHelper(t *testing.T) {
	if os.Getenv("GO_TEST_SUBPROCESS") != "1" {
		return
	}
	// Run main() with arguments passed after --
	args := []string{"agent-pair"}
	for i, arg := range os.Args {
		if arg == "--" {
			args = append(args, os.Args[i+1:]...)
			break
		}
	}
	os.Args = args
	main()
}

func runMainSubprocess(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	cmdArgs := []string{"-test.run=TestMainProcessHelper", "--"}
	cmdArgs = append(cmdArgs, args...)

	cacheDir := t.TempDir()
	cmd := exec.Command(os.Args[0], cmdArgs...)
	env := make([]string, 0, len(os.Environ())+3)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "HOME", "XDG_CACHE_HOME", "TMUX", "TMUX_PANE", "ZELLIJ", "ZELLIJ_PANE_ID", "HERDR_PANE_ID", "HERDR_SESSION", "WEZTERM_PANE", "WEZTERM_UNIX_SOCKET", "WEZTERM_EXECUTABLE":
			continue
		}
		env = append(env, entry)
	}
	cmd.Env = append(env, "GO_TEST_SUBPROCESS=1", "HOME="+cacheDir, "XDG_CACHE_HOME="+cacheDir)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			t.Fatalf("failed to run subprocess: %v", err)
		}
	}

	return stdout.String(), stderr.String(), exitCode
}

func TestMainDispatch(t *testing.T) {
	t.Run("no args prints usage and exits 1", func(t *testing.T) {
		stdout, _, code := runMainSubprocess(t)
		if code != 1 {
			t.Errorf("exit code = %d, want 1", code)
		}
		if !strings.Contains(stdout, "agent-pair: Multi-Agent Pair Programming CLI") {
			t.Errorf("expected usage on stdout, got: %s", stdout)
		}
	})

	t.Run("help prints usage and exits 0", func(t *testing.T) {
		stdout, _, code := runMainSubprocess(t, "help")
		if code != 0 {
			t.Errorf("exit code = %d, want 0", code)
		}
		if !strings.Contains(stdout, "agent-pair: Multi-Agent Pair Programming CLI") {
			t.Errorf("expected usage on stdout, got: %s", stdout)
		}
	})

	t.Run("--help prints usage and exits 0", func(t *testing.T) {
		stdout, _, code := runMainSubprocess(t, "--help")
		if code != 0 {
			t.Errorf("exit code = %d, want 0", code)
		}
		if !strings.Contains(stdout, "agent-pair: Multi-Agent Pair Programming CLI") {
			t.Errorf("expected usage on stdout, got: %s", stdout)
		}
	})

	t.Run("unknown command exits 1 and prints error", func(t *testing.T) {
		_, stderr, code := runMainSubprocess(t, "unknown-cmd")
		if code != 1 {
			t.Errorf("exit code = %d, want 1", code)
		}
		if !strings.Contains(stderr, "Unknown command: unknown-cmd") {
			t.Errorf("expected unknown command in stderr, got: %s", stderr)
		}
	})

	t.Run("command error exits 1 with Error prefix", func(t *testing.T) {
		_, stderr, code := runMainSubprocess(t, "status")
		if code != 1 {
			t.Errorf("exit code = %d, want 1", code)
		}
		if !strings.Contains(stderr, "Error:") {
			t.Errorf("expected Error: prefix on stderr, got: %s", stderr)
		}
	})
}
