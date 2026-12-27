package agent

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"

	"github.com/cpro/agent-pair/pkg/protocol"
)

type OpenCodeAgent struct{}

func init() {
	Register(&OpenCodeAgent{})
}

func (o *OpenCodeAgent) Name() string {
	return "opencode"
}

func (o *OpenCodeAgent) Available() bool {
	_, err := exec.LookPath("opencode")
	return err == nil
}

func (o *OpenCodeAgent) DefaultCallsign(model string) string {
	m := strings.ToLower(model)
	if strings.Contains(m, "muse") {
		return "muse"
	}
	if strings.Contains(m, "qwen") {
		return "qwen"
	}
	if strings.Contains(m, "gemma") {
		return "gemma"
	}
	if strings.Contains(m, "deepseek") {
		return "deepseek"
	}
	return "opencode"
}

func (o *OpenCodeAgent) BuildLaunchCommand(opts LaunchOptions) ([]string, map[string]string, error) {
	cmd := []string{"opencode"}

	// No default model: the follower reads the whole workspace, so which model
	// and which provider sees it has to be a deliberate choice.
	if opts.Model == "" {
		return nil, nil, fmt.Errorf("opencode follower needs an explicit --model (run `agent-pair models opencode`); pick one your organization has approved to receive this repository's contents")
	}
	switch {
	case supportsFlag("opencode", "-m"):
		cmd = append(cmd, "-m", opts.Model)
	case supportsFlag("opencode", "--model"):
		cmd = append(cmd, "--model", opts.Model)
	default:
		return nil, nil, fmt.Errorf("installed opencode binary does not advertise -m/--model on its root command (OpenCode v2 moved model and agent selection under `opencode run`); use OpenCode v1 or a different follower")
	}

	if opts.ReadOnly {
		if !supportsFlag("opencode", "--agent") {
			return nil, nil, fmt.Errorf("installed opencode binary does not advertise --agent on its root command (OpenCode v2 moved --agent under `opencode run`); use OpenCode v1 or a different read-only follower")
		}
		// Plan mode denies edit and write tools natively
		cmd = append(cmd, "--agent", "plan")
	} else {
		if !supportsFlag("opencode", "--auto") {
			return nil, nil, fmt.Errorf("installed opencode binary does not support --auto for write-enabled auto-approval; upgrade opencode or use read-only mode")
		}
		if supportsFlag("opencode", "--agent") {
			cmd = append(cmd, "--agent", "build")
		}
		cmd = append(cmd, "--auto")
	}
	// Load no third-party plugins in either mode when supported: they add
	// unvetted tools and paths for data to leave the machine.
	if supportsFlag("opencode", "--pure") {
		cmd = append(cmd, "--pure")
	}

	return cmd, nil, nil
}

func (o *OpenCodeAgent) IsReady(screenOutput string) bool {
	clean := protocol.CleanTUIArtifacts(screenOutput)
	if !strings.Contains(clean, "Ask anything") &&
		!strings.Contains(clean, "OpenCode") &&
		!strings.Contains(clean, "Plan ·") &&
		!strings.Contains(clean, "Build ·") {
		return false
	}

	dialogPhrases := []string{
		"Permission required",
		"Allow once",
		"Do you trust",
	}
	if isBlockedByDialog(clean, dialogPhrases, []string{"Ask anything"}) {
		return false
	}
	return true
}

func (o *OpenCodeAgent) IsTurnFinished(screenOutput string, callsign string, turnID string) bool {
	clean := protocol.CleanTUIArtifacts(screenOutput)

	// Must not be currently generating/thinking
	if strings.Contains(clean, "esc interrupt") || strings.Contains(clean, "Thinking") || strings.Contains(clean, "⠹") {
		return false
	}

	// Completion badge is present in OpenCode upon turn finish (e.g. ▣ Plan · Muse Spark 1.3 Free · 7.6s)
	if strings.Contains(clean, "▣") {
		return true
	}

	// Or if turn closing marker is present
	if protocol.HasTurnFinished(screenOutput, callsign, turnID) {
		return true
	}

	return false
}

func (o *OpenCodeAgent) StopCommand() string {
	return "exit"
}

func (o *OpenCodeAgent) ListModels() ([]string, error) {
	cmd := exec.Command("opencode", "models")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil, err
	}

	var models []string
	lines := strings.Split(stdout.String(), "\n")
	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		if trimmed != "" {
			models = append(models, trimmed)
		}
	}
	return models, nil
}
