package mux

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

type recordedCall struct {
	args   []string
	stdin  []byte
	socket string
}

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

func setupMockWezTerm(t *testing.T, body string) (string, string) {
	t.Helper()
	binDir := t.TempDir()
	logDir := t.TempDir()

	// Record each invocation's argv (NUL-separated), exact stdin bytes, and
	// WEZTERM_UNIX_SOCKET so assertions do not depend on whitespace splitting.
	script := `#!/bin/sh
log_dir='` + logDir + `'
counter_file="$log_dir/count"
n=0
if [ -f "$counter_file" ]; then
  n=$(cat "$counter_file")
fi
n=$((n + 1))
printf '%s' "$n" > "$counter_file"
for arg in "$@"; do
  printf '%s\0' "$arg" >> "$log_dir/$n.args"
done
printf '%s' "${WEZTERM_UNIX_SOCKET:-}" > "$log_dir/$n.sock"
cat > "$log_dir/$n.stdin"
stdin_file="$log_dir/$n.stdin"
` + body + `
`
	if err := os.WriteFile(filepath.Join(binDir, "wezterm"), []byte(script), 0755); err != nil {
		t.Fatalf("failed to write mock wezterm: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return binDir, logDir
}

func readRecordedCalls(t *testing.T, logDir string) []recordedCall {
	t.Helper()
	rawCount, err := os.ReadFile(filepath.Join(logDir, "count"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("failed to read call count: %v", err)
	}
	count, err := strconv.Atoi(strings.TrimSpace(string(rawCount)))
	if err != nil {
		t.Fatalf("invalid call count %q: %v", rawCount, err)
	}
	calls := make([]recordedCall, 0, count)
	for i := 1; i <= count; i++ {
		rawArgs, err := os.ReadFile(filepath.Join(logDir, fmt.Sprintf("%d.args", i)))
		if err != nil {
			t.Fatalf("failed to read args for call %d: %v", i, err)
		}
		var args []string
		if len(rawArgs) > 0 {
			args = strings.Split(strings.TrimSuffix(string(rawArgs), "\x00"), "\x00")
		}
		stdinBytes, err := os.ReadFile(filepath.Join(logDir, fmt.Sprintf("%d.stdin", i)))
		if err != nil {
			t.Fatalf("failed to read stdin for call %d: %v", i, err)
		}
		sockBytes, err := os.ReadFile(filepath.Join(logDir, fmt.Sprintf("%d.sock", i)))
		if err != nil {
			t.Fatalf("failed to read socket for call %d: %v", i, err)
		}
		calls = append(calls, recordedCall{
			args:   args,
			stdin:  stdinBytes,
			socket: string(sockBytes),
		})
	}
	return calls
}

func TestWezTermMuxWhenUnavailable(t *testing.T) {
	clearMuxEnv(t)
	t.Setenv("PATH", t.TempDir())
	wm := &WezTermMux{}

	if wm.Name() != "wezterm" {
		t.Fatalf("Name() = %q, want %q", wm.Name(), "wezterm")
	}
	if wm.Available() {
		t.Fatal("expected Available() = false in empty PATH")
	}

	handle := &PaneHandle{MuxName: "wezterm", PaneID: "7"}
	if _, err := wm.CreatePane(PaneOptions{}); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("CreatePane error = %v, want not installed", err)
	}
	if _, err := wm.PaneAlive(handle); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("PaneAlive error = %v, want not installed", err)
	}
	if err := wm.SendText(handle, "hello"); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("SendText error = %v, want not installed", err)
	}
	if _, err := wm.CaptureOutput(handle); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("CaptureOutput error = %v, want not installed", err)
	}
	if err := wm.ClosePane(handle); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("ClosePane error = %v, want not installed", err)
	}
}

func TestWezTermDetectActive(t *testing.T) {
	wm := &WezTermMux{}
	tests := []struct {
		pane string
		want bool
	}{
		{"", false},
		{"0", true},
		{"42", true},
		{"00", false},
		{"-1", false},
		{"+1", false},
		{" 1", false},
		{"1 ", false},
		{"abc", false},
		{"18446744073709551616", false},
	}

	for _, tt := range tests {
		t.Run("pane="+tt.pane, func(t *testing.T) {
			clearMuxEnv(t)
			t.Setenv("WEZTERM_PANE", tt.pane)
			if got := wm.DetectActive(); got != tt.want {
				t.Errorf("DetectActive() with WEZTERM_PANE=%q = %v, want %v", tt.pane, got, tt.want)
			}
		})
	}
}

func TestWezTermRegistrationAndPriority(t *testing.T) {
	snapshotRegistry(t)
	clearMuxEnv(t)

	binDir := t.TempDir()
	for name, script := range map[string]string{
		"tmux":    "#!/bin/sh\nexit 0\n",
		"zellij":  "#!/bin/sh\nexit 0\n",
		"wezterm": "#!/bin/sh\nexit 0\n",
		"herdr":   "#!/bin/sh\nif [ \"$1 $2\" = \"status server\" ]; then echo \"server running\"; fi\nexit 0\n",
	} {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(script), 0755); err != nil {
			t.Fatalf("failed to write mock %s: %v", name, err)
		}
	}
	t.Run("explicit get from init registration", func(t *testing.T) {
		t.Setenv("PATH", binDir)
		m, err := Get("wezterm")
		if err != nil || m.Name() != "wezterm" {
			t.Fatalf("Get(wezterm) = %v, %v", m, err)
		}
	})

	t.Setenv("PATH", binDir)
	registry = map[string]Multiplexer{
		"tmux":    &TmuxMux{},
		"zellij":  &ZellijMux{},
		"herdr":   &HerdrMux{},
		"wezterm": &WezTermMux{},
	}

	t.Run("installed wezterm without WEZTERM_PANE is ignored when no herdr server", func(t *testing.T) {
		noHerdrDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(noHerdrDir, "wezterm"), []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
			t.Fatalf("failed to write mock wezterm: %v", err)
		}
		t.Setenv("PATH", noHerdrDir)
		clearMuxEnv(t)
		if _, err := DetectActive(); err == nil || !strings.Contains(err.Error(), "not running inside") {
			t.Fatalf("expected error without active mux, got %v", err)
		}
	})

	t.Run("tmux inside wezterm selects tmux", func(t *testing.T) {
		clearMuxEnv(t)
		t.Setenv("TMUX", "/tmp/tmux/default,1,0")
		t.Setenv("WEZTERM_PANE", "0")
		m, err := DetectActive()
		if err != nil || m.Name() != "tmux" {
			t.Fatalf("DetectActive() = %v, %v; want tmux", m, err)
		}
		explicit, err := DetectOrGet("wezterm")
		if err != nil || explicit.Name() != "wezterm" {
			t.Fatalf("DetectOrGet(wezterm) = %v, %v; want wezterm", explicit, err)
		}
	})

	t.Run("zellij inside wezterm selects zellij", func(t *testing.T) {
		clearMuxEnv(t)
		t.Setenv("ZELLIJ", "0")
		t.Setenv("WEZTERM_PANE", "0")
		m, err := DetectActive()
		if err != nil || m.Name() != "zellij" {
			t.Fatalf("DetectActive() = %v, %v; want zellij", m, err)
		}
	})

	t.Run("herdr env inside wezterm selects herdr", func(t *testing.T) {
		clearMuxEnv(t)
		t.Setenv("HERDR_PANE_ID", "w1:p1")
		t.Setenv("WEZTERM_PANE", "0")
		m, err := DetectActive()
		if err != nil || m.Name() != "herdr" {
			t.Fatalf("DetectActive() = %v, %v; want herdr", m, err)
		}
	})

	t.Run("herdr session env inside wezterm selects herdr", func(t *testing.T) {
		clearMuxEnv(t)
		t.Setenv("HERDR_SESSION", "main")
		t.Setenv("WEZTERM_PANE", "0")
		m, err := DetectActive()
		if err != nil || m.Name() != "herdr" {
			t.Fatalf("DetectActive() = %v, %v; want herdr", m, err)
		}
	})

	t.Run("background herdr server does not hijack native wezterm", func(t *testing.T) {
		clearMuxEnv(t)
		t.Setenv("WEZTERM_PANE", "0")
		m, err := DetectActive()
		if err != nil || m.Name() != "wezterm" {
			t.Fatalf("DetectActive() = %v, %v; want wezterm", m, err)
		}
	})

	t.Run("active wezterm missing from PATH does not fall back to herdr server", func(t *testing.T) {
		herdrOnlyDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(herdrOnlyDir, "herdr"), []byte("#!/bin/sh\nif [ \"$1 $2\" = \"status server\" ]; then echo \"server running\"; fi\nexit 0\n"), 0755); err != nil {
			t.Fatalf("failed to write mock herdr: %v", err)
		}
		t.Setenv("PATH", herdrOnlyDir)
		clearMuxEnv(t)
		t.Setenv("WEZTERM_PANE", "0")
		if _, err := DetectActive(); err == nil || !strings.Contains(err.Error(), "not installed or available") {
			t.Fatalf("expected missing wezterm error, got %v", err)
		}
	})

	t.Run("background herdr server still detected without wezterm env", func(t *testing.T) {
		clearMuxEnv(t)
		m, err := DetectActive()
		if err != nil || m.Name() != "herdr" {
			t.Fatalf("DetectActive() = %v, %v; want herdr", m, err)
		}
	})
}

func TestWezTermCreatePane(t *testing.T) {
	t.Run("horizontal default with cwd spaces and direct argv", func(t *testing.T) {
		clearMuxEnv(t)
		stateFile := filepath.Join(t.TempDir(), "panes.json")
		if err := os.WriteFile(stateFile, []byte(`[{"pane_id":0}]`), 0644); err != nil {
			t.Fatalf("WriteFile failed: %v", err)
		}
		_, logDir := setupMockWezTerm(t, `
case "$3" in
  list)
    cat '`+stateFile+`'
    ;;
  split-pane)
    echo '[{"pane_id":0},{"pane_id":7}]' > '`+stateFile+`'
    echo "warning: harmless notice" >&2
    echo "7"
    ;;
esac
`)
		t.Setenv("WEZTERM_PANE", "0")
		t.Setenv("WEZTERM_UNIX_SOCKET", "/tmp/wezterm/gui-sock-1")

		cwd := filepath.Join(t.TempDir(), "dir with spaces")
		cmd := []string{"codex", "--no-alt-screen", "-m", "model; touch /tmp/pwned", "it's"}
		handle, err := (&WezTermMux{}).CreatePane(PaneOptions{
			Title:     "[pair:codex]",
			Cwd:       cwd,
			Command:   cmd,
			Direction: "horizontal",
			Size:      0,
		})
		if err != nil {
			t.Fatalf("CreatePane failed: %v", err)
		}
		if handle.MuxName != "wezterm" || handle.PaneID != "7" || handle.SessionName != "/tmp/wezterm/gui-sock-1" {
			t.Fatalf("unexpected handle: %+v", handle)
		}

		calls := readRecordedCalls(t, logDir)
		if len(calls) != 3 {
			t.Fatalf("got %d calls, want 3 (list, split-pane, list)", len(calls))
		}
		wantSplit := []string{
			"cli", "--no-auto-start", "split-pane",
			"--pane-id", "0", "--right", "--percent", "45",
			"--cwd", cwd,
			"--", "codex", "--no-alt-screen", "-m", "model; touch /tmp/pwned", "it's",
		}
		if !reflect.DeepEqual(calls[1].args, wantSplit) {
			t.Errorf("split args = %#v, want %#v", calls[1].args, wantSplit)
		}
		for i, c := range calls {
			if c.socket != "/tmp/wezterm/gui-sock-1" {
				t.Errorf("call %d socket = %q, want %q", i, c.socket, "/tmp/wezterm/gui-sock-1")
			}
			if len(c.args) > 2 && c.args[2] == "activate-pane" {
				t.Errorf("unexpected activate-pane call: %#v", c.args)
			}
		}
	})

	t.Run("vertical split and custom percent", func(t *testing.T) {
		clearMuxEnv(t)
		stateFile := filepath.Join(t.TempDir(), "panes.json")
		_ = os.WriteFile(stateFile, []byte(`[{"pane_id":2}]`), 0644)
		_, logDir := setupMockWezTerm(t, `
case "$3" in
  list) cat '`+stateFile+`' ;;
  split-pane)
    echo '[{"pane_id":2},{"pane_id":9}]' > '`+stateFile+`'
    echo "9"
    ;;
esac
`)
		t.Setenv("WEZTERM_PANE", "2")
		handle, err := (&WezTermMux{}).CreatePane(PaneOptions{Direction: "vertical", Size: 30})
		if err != nil {
			t.Fatalf("CreatePane failed: %v", err)
		}
		if handle.PaneID != "9" {
			t.Fatalf("PaneID = %q, want 9", handle.PaneID)
		}
		calls := readRecordedCalls(t, logDir)
		wantSplit := []string{"cli", "--no-auto-start", "split-pane", "--pane-id", "2", "--bottom", "--percent", "30"}
		if !reflect.DeepEqual(calls[1].args, wantSplit) {
			t.Errorf("split args = %#v, want %#v", calls[1].args, wantSplit)
		}
	})

	t.Run("invalid percent rejected before split", func(t *testing.T) {
		clearMuxEnv(t)
		_, logDir := setupMockWezTerm(t, `
if [ "$3" = "list" ]; then echo '[{"pane_id":0}]'; fi
`)
		t.Setenv("WEZTERM_PANE", "0")
		for _, size := range []int{-10, 100} {
			if _, err := (&WezTermMux{}).CreatePane(PaneOptions{Size: size}); err == nil || !strings.Contains(err.Error(), "1 and 99") {
				t.Fatalf("Size=%d: expected invalid size error, got %v", size, err)
			}
		}
		for _, c := range readRecordedCalls(t, logDir) {
			if len(c.args) > 2 && c.args[2] == "split-pane" {
				t.Fatalf("split-pane should not have been called: %#v", c.args)
			}
		}
	})

	t.Run("missing invalid or stale WEZTERM_PANE fails closed", func(t *testing.T) {
		for _, pane := range []string{"", "bad", "99"} {
			t.Run("pane="+pane, func(t *testing.T) {
				clearMuxEnv(t)
				_, logDir := setupMockWezTerm(t, `
if [ "$3" = "list" ]; then echo '[{"pane_id":0}]'; fi
`)
				t.Setenv("WEZTERM_PANE", pane)
				if _, err := (&WezTermMux{}).CreatePane(PaneOptions{}); err == nil {
					t.Fatalf("expected CreatePane to fail for WEZTERM_PANE=%q", pane)
				}
				for _, c := range readRecordedCalls(t, logDir) {
					if len(c.args) > 2 && c.args[2] == "split-pane" {
						t.Fatalf("split-pane should not run for WEZTERM_PANE=%q", pane)
					}
				}
			})
		}
	})

	t.Run("rejects invalid duplicate or leader pane id without killing", func(t *testing.T) {
		cases := []struct {
			name     string
			splitOut string
		}{
			{"empty", ""},
			{"non-numeric", "pane-7"},
			{"leading zero", "07"},
			{"leader id", "0"},
			{"pre-existing id", "5"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				clearMuxEnv(t)
				_, logDir := setupMockWezTerm(t, `
case "$3" in
  list) echo '[{"pane_id":0},{"pane_id":5}]' ;;
  split-pane) printf '%s\n' '`+tc.splitOut+`' ;;
esac
`)
				t.Setenv("WEZTERM_PANE", "0")
				handle, err := (&WezTermMux{}).CreatePane(PaneOptions{})
				if err == nil || handle != nil {
					t.Fatalf("CreatePane() = (%+v, %v), want (nil, error)", handle, err)
				}
				for _, c := range readRecordedCalls(t, logDir) {
					if len(c.args) > 2 && c.args[2] == "kill-pane" {
						t.Fatalf("kill-pane must not be called for invalid output %q", tc.splitOut)
					}
				}
			})
		}
	})

	t.Run("fails when post-split enumeration fails", func(t *testing.T) {
		clearMuxEnv(t)
		stateFile := filepath.Join(t.TempDir(), "split-done")
		setupMockWezTerm(t, `
case "$3" in
  list)
    if [ -f '`+stateFile+`' ]; then echo "socket gone" >&2; exit 1; fi
    echo '[{"pane_id":0}]'
    ;;
  split-pane)
    : > '`+stateFile+`'
    echo "12"
    ;;
esac
`)
		t.Setenv("WEZTERM_PANE", "0")
		if _, err := (&WezTermMux{}).CreatePane(PaneOptions{}); err == nil || !strings.Contains(err.Error(), "failed to verify it is live") {
			t.Fatalf("expected post-split verification error, got %v", err)
		}
	})

	t.Run("fails when newly created pane exits before verification", func(t *testing.T) {
		clearMuxEnv(t)
		setupMockWezTerm(t, `
case "$3" in
  list) echo '[{"pane_id":0}]' ;;
  split-pane) echo "12" ;;
esac
`)
		t.Setenv("WEZTERM_PANE", "0")
		if _, err := (&WezTermMux{}).CreatePane(PaneOptions{}); err == nil || !strings.Contains(err.Error(), "exited before") {
			t.Fatalf("expected early exit error, got %v", err)
		}
	})
}

func TestWezTermSendText(t *testing.T) {
	t.Run("sends exact multiline unicode payload via stdin then single CR", func(t *testing.T) {
		clearMuxEnv(t)
		_, logDir := setupMockWezTerm(t, `
if [ "$3" = "list" ]; then echo '[{"pane_id":7}]'; fi
`)
		t.Setenv("WEZTERM_UNIX_SOCKET", "/tmp/other-sock")
		handle := &PaneHandle{MuxName: "wezterm", PaneID: "7", SessionName: "/tmp/target-sock"}

		payload := "[ CQ gemini -> codex #a1b2 ]\n\n--leading-dash\nПривет 🚀 'single' \"double\" $(id) ; `code`\n```go\nfmt.Println(\"hi\t  \")\n```\n" + strings.Repeat("x", 128*1024) + "\n\n[ gemini over #a1b2 ]"
		if err := (&WezTermMux{}).SendText(handle, payload); err != nil {
			t.Fatalf("SendText failed: %v", err)
		}

		calls := readRecordedCalls(t, logDir)
		if len(calls) != 3 {
			t.Fatalf("got %d calls, want 3 (list, paste, enter)", len(calls))
		}
		if !reflect.DeepEqual(calls[1].args, []string{"cli", "--no-auto-start", "send-text", "--pane-id", "7"}) {
			t.Errorf("paste args = %#v", calls[1].args)
		}
		if string(calls[1].stdin) != payload {
			t.Errorf("paste stdin mismatch: len=%d want=%d", len(calls[1].stdin), len(payload))
		}
		if !reflect.DeepEqual(calls[2].args, []string{"cli", "--no-auto-start", "send-text", "--pane-id", "7", "--no-paste"}) {
			t.Errorf("enter args = %#v", calls[2].args)
		}
		if string(calls[2].stdin) != "\r" {
			t.Errorf("enter stdin = %q, want %q", string(calls[2].stdin), "\r")
		}
		for i, c := range calls {
			if c.socket != "/tmp/target-sock" {
				t.Errorf("call %d socket = %q, want /tmp/target-sock", i, c.socket)
			}
		}
	})

	t.Run("does not send enter when paste fails", func(t *testing.T) {
		clearMuxEnv(t)
		_, logDir := setupMockWezTerm(t, `
case "$3" in
  list) echo '[{"pane_id":7}]' ;;
  send-text) echo "paste failed" >&2; exit 1 ;;
esac
`)
		handle := &PaneHandle{MuxName: "wezterm", PaneID: "7"}
		if err := (&WezTermMux{}).SendText(handle, "hello"); err == nil || !strings.Contains(err.Error(), "paste failed") {
			t.Fatalf("expected paste failure, got %v", err)
		}
		if got := len(readRecordedCalls(t, logDir)); got != 2 {
			t.Fatalf("got %d calls, want 2 (list, failed paste) with no Enter", got)
		}
	})

	t.Run("returns error when enter fails after paste succeeds", func(t *testing.T) {
		clearMuxEnv(t)
		_, logDir := setupMockWezTerm(t, `
case "$3" in
  list) echo '[{"pane_id":7}]' ;;
  send-text)
    if [ "$6" = "--no-paste" ]; then echo "enter failed" >&2; exit 1; fi
    exit 0
    ;;
esac
`)
		if err := (&WezTermMux{}).SendText(&PaneHandle{MuxName: "wezterm", PaneID: "7"}, "hello"); err == nil || !strings.Contains(err.Error(), "enter failed") {
			t.Fatalf("expected Enter failure, got %v", err)
		}
		if got := len(readRecordedCalls(t, logDir)); got != 3 {
			t.Fatalf("got %d calls, want 3 (list, paste, failed enter)", got)
		}
	})

	t.Run("refuses to send text to leader pane on same or unknown socket", func(t *testing.T) {
		clearMuxEnv(t)
		_, logDir := setupMockWezTerm(t, `
if [ "$3" = "list" ]; then echo '[{"pane_id":0}]'; fi
`)
		wm := &WezTermMux{}

		t.Setenv("WEZTERM_PANE", "0")
		t.Setenv("WEZTERM_UNIX_SOCKET", "/tmp/wezterm/sock-a")
		if err := wm.SendText(&PaneHandle{MuxName: "wezterm", PaneID: "0", SessionName: "/tmp/wezterm//sock-a"}, "hi"); err == nil || !strings.Contains(err.Error(), "leader wezterm pane") {
			t.Fatalf("expected leader guard error on same socket, got %v", err)
		}

		t.Setenv("WEZTERM_UNIX_SOCKET", "")
		if err := wm.SendText(&PaneHandle{MuxName: "wezterm", PaneID: "0", SessionName: "/tmp/wezterm/sock-b"}, "hi"); err == nil || !strings.Contains(err.Error(), "leader wezterm pane") {
			t.Fatalf("expected conservative leader guard error with unknown current socket, got %v", err)
		}

		t.Setenv("WEZTERM_UNIX_SOCKET", "/tmp/wezterm/sock-a")
		if err := wm.SendText(&PaneHandle{MuxName: "wezterm", PaneID: "0", SessionName: "/tmp/wezterm/sock-b"}, "hi"); err != nil {
			t.Fatalf("expected SendText on distinct socket to succeed, got %v", err)
		}
		calls := readRecordedCalls(t, logDir)
		var sendCalls []recordedCall
		for _, c := range calls {
			if len(c.args) > 2 && c.args[2] == "send-text" {
				sendCalls = append(sendCalls, c)
			}
		}
		if len(sendCalls) != 2 || sendCalls[0].socket != "/tmp/wezterm/sock-b" {
			t.Fatalf("unexpected send-text calls: %#v", sendCalls)
		}
	})

	t.Run("rejects empty text invalid handle and dead pane", func(t *testing.T) {
		clearMuxEnv(t)
		_, logDir := setupMockWezTerm(t, `
if [ "$3" = "list" ]; then echo '[{"pane_id":0}]'; fi
`)
		wm := &WezTermMux{}
		if err := wm.SendText(nil, "hi"); err == nil {
			t.Error("expected error for nil handle")
		}
		if err := wm.SendText(&PaneHandle{MuxName: "wezterm", PaneID: "bad"}, "hi"); err == nil {
			t.Error("expected error for invalid pane id")
		}
		if err := wm.SendText(&PaneHandle{MuxName: "wezterm", PaneID: "0"}, ""); err == nil {
			t.Error("expected error for empty text")
		}
		if err := wm.SendText(&PaneHandle{MuxName: "wezterm", PaneID: "9"}, "hi"); err == nil || !strings.Contains(err.Error(), "not live") {
			t.Errorf("expected not live error, got %v", err)
		}
		for _, c := range readRecordedCalls(t, logDir) {
			if len(c.args) > 2 && c.args[2] == "send-text" {
				t.Fatalf("send-text should not have been called: %#v", c.args)
			}
		}
	})
}

func TestWezTermCaptureOutputAndPaneAlive(t *testing.T) {
	t.Run("capture reads deep scrollback and excludes stderr", func(t *testing.T) {
		clearMuxEnv(t)
		_, logDir := setupMockWezTerm(t, `
if [ "$3" = "get-text" ]; then
  echo "noisy warning" >&2
  printf 'line 1\nline 2\n'
fi
`)
		handle := &PaneHandle{MuxName: "wezterm", PaneID: "7", SessionName: "/tmp/pin-sock"}
		out, err := (&WezTermMux{}).CaptureOutput(handle)
		if err != nil {
			t.Fatalf("CaptureOutput failed: %v", err)
		}
		if out != "line 1\nline 2\n" {
			t.Errorf("CaptureOutput = %q, want %q", out, "line 1\nline 2\n")
		}
		calls := readRecordedCalls(t, logDir)
		want := []string{"cli", "--no-auto-start", "get-text", "--pane-id", "7", "--start-line=-1000000"}
		if len(calls) != 1 || !reflect.DeepEqual(calls[0].args, want) || calls[0].socket != "/tmp/pin-sock" {
			t.Errorf("unexpected capture call: %#v", calls)
		}
	})

	t.Run("capture rejects missing or invalid pane id", func(t *testing.T) {
		clearMuxEnv(t)
		setupMockWezTerm(t, `exit 0`)
		wm := &WezTermMux{}
		if _, err := wm.CaptureOutput(nil); err == nil {
			t.Error("expected error for nil handle")
		}
		if _, err := wm.CaptureOutput(&PaneHandle{MuxName: "wezterm", PaneID: "x"}); err == nil {
			t.Error("expected error for invalid pane id")
		}
	})

	t.Run("PaneAlive distinguishes closed pane from unreachable server and malformed json", func(t *testing.T) {
		clearMuxEnv(t)
		setupMockWezTerm(t, `echo '[{"pane_id":0},{"pane_id":3}]'`)
		wm := &WezTermMux{}
		if alive, err := wm.PaneAlive(&PaneHandle{PaneID: "3"}); err != nil || !alive {
			t.Errorf("PaneAlive(3) = (%v, %v), want (true, nil)", alive, err)
		}
		if alive, err := wm.PaneAlive(&PaneHandle{PaneID: "9"}); err != nil || alive {
			t.Errorf("PaneAlive(9) = (%v, %v), want (false, nil)", alive, err)
		}
		if alive, err := wm.PaneAlive(nil); err != nil || alive {
			t.Errorf("PaneAlive(nil) = (%v, %v), want (false, nil)", alive, err)
		}

		setupMockWezTerm(t, `echo "connection refused" >&2; exit 1`)
		if alive, err := wm.PaneAlive(&PaneHandle{PaneID: "3"}); err == nil || alive {
			t.Errorf("unreachable server: PaneAlive = (%v, %v), want (false, error)", alive, err)
		}

		for _, bad := range []string{"not-json", "null", `[{}]`} {
			setupMockWezTerm(t, `printf '%s\n' '`+bad+`'`)
			if alive, err := wm.PaneAlive(&PaneHandle{PaneID: "3"}); err == nil || alive {
				t.Errorf("bad json %q: PaneAlive = (%v, %v), want (false, error)", bad, alive, err)
			}
		}
	})
}

func TestWezTermClosePane(t *testing.T) {
	t.Run("idempotent for empty and already closed pane", func(t *testing.T) {
		clearMuxEnv(t)
		_, logDir := setupMockWezTerm(t, `
if [ "$3" = "list" ]; then echo '[{"pane_id":0}]'; fi
`)
		wm := &WezTermMux{}
		if err := wm.ClosePane(nil); err != nil {
			t.Fatalf("ClosePane(nil) failed: %v", err)
		}
		if err := wm.ClosePane(&PaneHandle{MuxName: "wezterm", PaneID: "9"}); err != nil {
			t.Fatalf("ClosePane(closed) failed: %v", err)
		}
		for _, c := range readRecordedCalls(t, logDir) {
			if len(c.args) > 2 && c.args[2] == "kill-pane" {
				t.Fatalf("unexpected kill-pane: %#v", c.args)
			}
		}
	})

	t.Run("refuses to close leader pane on same socket but allows different socket", func(t *testing.T) {
		clearMuxEnv(t)
		_, logDir := setupMockWezTerm(t, `
if [ "$3" = "list" ]; then echo '[{"pane_id":0}]'; fi
`)
		t.Setenv("WEZTERM_PANE", "0")
		t.Setenv("WEZTERM_UNIX_SOCKET", "/tmp/wezterm/sock-a")
		wm := &WezTermMux{}

		if err := wm.ClosePane(&PaneHandle{MuxName: "wezterm", PaneID: "0", SessionName: "/tmp/wezterm//sock-a"}); err == nil {
			t.Fatal("expected ClosePane to refuse closing leader pane on same socket")
		}
		if err := wm.ClosePane(&PaneHandle{MuxName: "wezterm", PaneID: "0", SessionName: "/tmp/wezterm/sock-b"}); err != nil {
			t.Fatalf("ClosePane on different socket failed: %v", err)
		}
		calls := readRecordedCalls(t, logDir)
		var killCalls []recordedCall
		for _, c := range calls {
			if len(c.args) > 2 && c.args[2] == "kill-pane" {
				killCalls = append(killCalls, c)
			}
		}
		if len(killCalls) != 1 || killCalls[0].socket != "/tmp/wezterm/sock-b" {
			t.Fatalf("unexpected kill calls: %#v", killCalls)
		}
	})

	t.Run("propagates unreachable server without killing", func(t *testing.T) {
		clearMuxEnv(t)
		_, logDir := setupMockWezTerm(t, `exit 1`)
		if err := (&WezTermMux{}).ClosePane(&PaneHandle{MuxName: "wezterm", PaneID: "7"}); err == nil {
			t.Fatal("expected error when server is unreachable")
		}
		for _, c := range readRecordedCalls(t, logDir) {
			if len(c.args) > 2 && c.args[2] == "kill-pane" {
				t.Fatalf("kill-pane must not run when server is unreachable")
			}
		}
	})

	t.Run("handles concurrent close on kill-pane error", func(t *testing.T) {
		clearMuxEnv(t)
		stateFile := filepath.Join(t.TempDir(), "panes.json")
		_ = os.WriteFile(stateFile, []byte(`[{"pane_id":7}]`), 0644)
		setupMockWezTerm(t, `
case "$3" in
  list) cat '`+stateFile+`' ;;
  kill-pane)
    echo '[]' > '`+stateFile+`'
    exit 1
    ;;
esac
`)
		if err := (&WezTermMux{}).ClosePane(&PaneHandle{MuxName: "wezterm", PaneID: "7"}); err != nil {
			t.Fatalf("expected concurrent close to succeed, got %v", err)
		}
	})

	t.Run("returns kill-pane error when pane remains alive", func(t *testing.T) {
		clearMuxEnv(t)
		setupMockWezTerm(t, `
case "$3" in
  list) echo '[{"pane_id":7}]' ;;
  kill-pane) echo "denied" >&2; exit 1 ;;
esac
`)
		if err := (&WezTermMux{}).ClosePane(&PaneHandle{MuxName: "wezterm", PaneID: "7"}); err == nil || !strings.Contains(err.Error(), "denied") {
			t.Fatalf("expected kill-pane error, got %v", err)
		}
	})
}
