package mux

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// wezTermScrollbackStart asks `wezterm cli get-text` to read far back into
// scrollback. WezTerm clamps negative offsets beyond the available history.
const wezTermScrollbackStart = "-1000000"

// wezTermCLITimeout bounds each local `wezterm cli` invocation so a hung
// socket cannot defeat startup or wait timeouts.
const wezTermCLITimeout = 10 * time.Second

type WezTermMux struct{}

func init() {
	Register(&WezTermMux{})
}

func (w *WezTermMux) Name() string {
	return "wezterm"
}

func (w *WezTermMux) Available() bool {
	_, err := exec.LookPath("wezterm")
	return err == nil
}

func (w *WezTermMux) DetectActive() bool {
	_, _, err := parseWezTermPaneID(os.Getenv("WEZTERM_PANE"))
	return err == nil
}

func parseWezTermPaneID(raw string) (string, uint64, error) {
	if raw == "" {
		return "", 0, fmt.Errorf("wezterm pane id is empty")
	}
	id, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || strconv.FormatUint(id, 10) != raw {
		return "", 0, fmt.Errorf("invalid wezterm pane id %q (expected non-negative decimal integer)", raw)
	}
	return raw, id, nil
}

func weztermSocket(handle *PaneHandle) string {
	if handle != nil && handle.SessionName != "" {
		return handle.SessionName
	}
	return os.Getenv("WEZTERM_UNIX_SOCKET")
}

func isLeaderPane(handle *PaneHandle, idStr string) bool {
	leaderIDStr, _, err := parseWezTermPaneID(os.Getenv("WEZTERM_PANE"))
	if err != nil || leaderIDStr != idStr {
		return false
	}
	handleSock := weztermSocket(handle)
	envSock := os.Getenv("WEZTERM_UNIX_SOCKET")
	// Only treat equal numeric IDs as distinct when both instance sockets are
	// known and differ; if either socket is missing, fail conservatively.
	if handleSock != "" && envSock != "" {
		return filepath.Clean(handleSock) == filepath.Clean(envSock)
	}
	return true
}

func withEnv(base []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(base)+1)
	replaced := false
	for _, entry := range base {
		if strings.HasPrefix(entry, prefix) {
			if !replaced {
				out = append(out, prefix+value)
				replaced = true
			}
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, prefix+value)
	}
	return out
}

func runWezTerm(handle *PaneHandle, stdin string, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), wezTermCLITimeout)
	defer cancel()

	cmdArgs := make([]string, 0, len(args)+2)
	cmdArgs = append(cmdArgs, "cli", "--no-auto-start")
	cmdArgs = append(cmdArgs, args...)
	cmd := exec.CommandContext(ctx, "wezterm", cmdArgs...)
	if socket := weztermSocket(handle); socket != "" {
		cmd.Env = withEnv(os.Environ(), "WEZTERM_UNIX_SOCKET", socket)
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func formatWezTermErr(stderr, stdout string) string {
	if msg := strings.TrimSpace(stderr); msg != "" {
		return msg
	}
	return strings.TrimSpace(stdout)
}

func (w *WezTermMux) listPanes(handle *PaneHandle) (map[uint64]struct{}, error) {
	stdout, stderr, err := runWezTerm(handle, "", "list", "--format", "json")
	if err != nil {
		return nil, fmt.Errorf("wezterm cli list failed: %w (output: %s)", err, formatWezTermErr(stderr, stdout))
	}

	var entries []struct {
		PaneID *uint64 `json:"pane_id"`
	}
	if err := json.Unmarshal([]byte(stdout), &entries); err != nil || entries == nil {
		return nil, fmt.Errorf("wezterm cli list returned invalid JSON (output: %s)", strings.TrimSpace(stdout))
	}

	panes := make(map[uint64]struct{}, len(entries))
	for i, entry := range entries {
		if entry.PaneID == nil {
			return nil, fmt.Errorf("wezterm cli list entry %d is missing pane_id", i)
		}
		panes[*entry.PaneID] = struct{}{}
	}
	return panes, nil
}

func (w *WezTermMux) CreatePane(opts PaneOptions) (*PaneHandle, error) {
	if !w.Available() {
		return nil, fmt.Errorf("wezterm is not installed")
	}

	leaderIDStr, leaderID, err := parseWezTermPaneID(os.Getenv("WEZTERM_PANE"))
	if err != nil {
		return nil, fmt.Errorf("WEZTERM_PANE must name a live pane: %w", err)
	}

	socket := os.Getenv("WEZTERM_UNIX_SOCKET")
	leaderHandle := &PaneHandle{
		MuxName:     w.Name(),
		PaneID:      leaderIDStr,
		SessionName: socket,
	}

	existingPanes, err := w.listPanes(leaderHandle)
	if err != nil {
		return nil, err
	}
	if _, ok := existingPanes[leaderID]; !ok {
		return nil, fmt.Errorf("WEZTERM_PANE=%s is not a live pane in the target WezTerm instance", leaderIDStr)
	}

	directionFlag := "--right"
	if opts.Direction == "vertical" || opts.Direction == "down" {
		directionFlag = "--bottom"
	}

	size := 45
	if opts.Size != 0 {
		if opts.Size < 1 || opts.Size >= 100 {
			return nil, fmt.Errorf("invalid wezterm pane size %d%% (must be between 1 and 99)", opts.Size)
		}
		size = opts.Size
	}

	// `wezterm cli split-pane` has no --no-focus flag and no per-pane title
	// flag (set-tab-title/set-window-title rename the whole tab or window).
	// Do not call `activate-pane` afterwards, because that would race with a
	// user switching tabs or windows and steal focus back.
	args := []string{
		"split-pane",
		"--pane-id", leaderIDStr,
		directionFlag,
		"--percent", strconv.Itoa(size),
	}
	if opts.Cwd != "" {
		args = append(args, "--cwd", opts.Cwd)
	}
	if len(opts.Command) > 0 {
		args = append(args, "--")
		args = append(args, opts.Command...)
	}

	stdout, stderr, err := runWezTerm(leaderHandle, "", args...)
	if err != nil {
		return nil, fmt.Errorf("wezterm split-pane failed: %w (output: %s)", err, formatWezTermErr(stderr, stdout))
	}

	newIDStr, newID, err := parseWezTermPaneID(strings.TrimSpace(stdout))
	if err != nil {
		return nil, fmt.Errorf("wezterm split-pane did not return a valid pane id (output: %q); check for and close any stray pane", strings.TrimSpace(stdout))
	}
	if newID == leaderID {
		return nil, fmt.Errorf("wezterm split-pane returned leader pane id %s; refusing to use it", newIDStr)
	}
	if _, existed := existingPanes[newID]; existed {
		return nil, fmt.Errorf("wezterm split-pane returned pre-existing pane id %s; refusing to use it", newIDStr)
	}

	handle := &PaneHandle{
		MuxName:     w.Name(),
		PaneID:      newIDStr,
		SessionName: socket,
	}

	alive, err := w.PaneAlive(handle)
	if err != nil {
		return nil, fmt.Errorf("created wezterm pane %s, but failed to verify it is live (check for and close any stray pane): %w", newIDStr, err)
	}
	if !alive {
		return nil, fmt.Errorf("wezterm pane %s exited before becoming addressable", newIDStr)
	}

	return handle, nil
}

func (w *WezTermMux) PaneAlive(handle *PaneHandle) (bool, error) {
	if !w.Available() {
		return false, fmt.Errorf("wezterm is not installed")
	}
	if handle == nil || handle.PaneID == "" {
		return false, nil
	}
	_, id, err := parseWezTermPaneID(handle.PaneID)
	if err != nil {
		return false, err
	}

	panes, err := w.listPanes(handle)
	if err != nil {
		return false, err
	}
	_, ok := panes[id]
	return ok, nil
}

func (w *WezTermMux) SendText(handle *PaneHandle, text string) error {
	if !w.Available() {
		return fmt.Errorf("wezterm is not installed")
	}
	if handle == nil || handle.PaneID == "" {
		return fmt.Errorf("refusing to send text without a resolved wezterm pane id")
	}
	idStr, _, err := parseWezTermPaneID(handle.PaneID)
	if err != nil {
		return fmt.Errorf("refusing to send text: %w", err)
	}
	if isLeaderPane(handle, idStr) {
		return fmt.Errorf("refusing to send text to leader wezterm pane %s", idStr)
	}
	if text == "" {
		return fmt.Errorf("refusing to send empty text to wezterm pane %s", idStr)
	}

	alive, err := w.PaneAlive(handle)
	if err != nil {
		return fmt.Errorf("failed to verify wezterm pane %s before sending text: %w", idStr, err)
	}
	if !alive {
		return fmt.Errorf("wezterm pane %s is not live", idStr)
	}

	// Send payload via stdin so large prompts, leading dashes, unicode, and
	// shell metacharacters are transferred verbatim as a bracketed paste when
	// the pane has bracketed paste mode enabled.
	if stdout, stderr, err := runWezTerm(handle, text, "send-text", "--pane-id", idStr); err != nil {
		return fmt.Errorf("wezterm send-text failed: %w (output: %s)", err, formatWezTermErr(stderr, stdout))
	}

	// Submit with a separate raw carriage return; never send Enter if pasting failed.
	if stdout, stderr, err := runWezTerm(handle, "\r", "send-text", "--pane-id", idStr, "--no-paste"); err != nil {
		return fmt.Errorf("wezterm send-text Enter failed: %w (output: %s)", err, formatWezTermErr(stderr, stdout))
	}

	return nil
}

func (w *WezTermMux) CaptureOutput(handle *PaneHandle) (string, error) {
	if !w.Available() {
		return "", fmt.Errorf("wezterm is not installed")
	}
	if handle == nil || handle.PaneID == "" {
		return "", fmt.Errorf("refusing to capture output without a resolved wezterm pane id")
	}
	idStr, _, err := parseWezTermPaneID(handle.PaneID)
	if err != nil {
		return "", fmt.Errorf("refusing to capture output: %w", err)
	}

	stdout, stderr, err := runWezTerm(handle, "", "get-text", "--pane-id", idStr, "--start-line="+wezTermScrollbackStart)
	if err != nil {
		return "", fmt.Errorf("wezterm get-text failed: %w (output: %s)", err, formatWezTermErr(stderr, stdout))
	}

	return stdout, nil
}

func (w *WezTermMux) ClosePane(handle *PaneHandle) error {
	if !w.Available() {
		return fmt.Errorf("wezterm is not installed")
	}
	if handle == nil || handle.PaneID == "" {
		return nil
	}
	idStr, _, err := parseWezTermPaneID(handle.PaneID)
	if err != nil {
		return fmt.Errorf("refusing to close pane: %w", err)
	}
	if isLeaderPane(handle, idStr) {
		return fmt.Errorf("refusing to close leader wezterm pane %s", idStr)
	}

	alive, err := w.PaneAlive(handle)
	if err != nil {
		return err
	}
	if !alive {
		return nil
	}

	if stdout, stderr, err := runWezTerm(handle, "", "kill-pane", "--pane-id", idStr); err != nil {
		if stillAlive, checkErr := w.PaneAlive(handle); checkErr == nil && !stillAlive {
			return nil
		}
		return fmt.Errorf("wezterm kill-pane failed: %w (output: %s)", err, formatWezTermErr(stderr, stdout))
	}
	return nil
}
