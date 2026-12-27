package mux

import (
	"fmt"
)

// PaneHandle represents a created pane across any multiplexer.
type PaneHandle struct {
	MuxName     string `json:"mux_name"`
	PaneID      string `json:"pane_id"`
	SessionName string `json:"session_name,omitempty"`
}

// PaneOptions configures how a pane is created.
type PaneOptions struct {
	Title     string
	Cwd       string
	Command   []string
	Direction string // "horizontal" or "vertical"
	Size      int    // percentage, e.g. 45
}

// Multiplexer abstracts terminal multiplexer / screen demuxer operations.
type Multiplexer interface {
	Name() string
	Available() bool
	DetectActive() bool
	CreatePane(opts PaneOptions) (*PaneHandle, error)
	PaneAlive(handle *PaneHandle) (bool, error)
	SendText(handle *PaneHandle, text string) error
	CaptureOutput(handle *PaneHandle) (string, error)
	ClosePane(handle *PaneHandle) error
}

// envActiveDetector is implemented by adapters whose DetectActive falls back
// to probing a background server, so auto-detection prefers an explicitly
// active terminal environment over an unrelated background server.
type envActiveDetector interface {
	detectEnvActive() bool
}

var registry = make(map[string]Multiplexer)

// Register registers a multiplexer implementation.
func Register(m Multiplexer) {
	registry[m.Name()] = m
}

// Get returns the multiplexer with the given name.
func Get(name string) (Multiplexer, error) {
	if m, ok := registry[name]; ok {
		if !m.Available() {
			return nil, fmt.Errorf("multiplexer %q is not installed or available on PATH", name)
		}
		return m, nil
	}
	return nil, fmt.Errorf("unknown multiplexer %q (supported: tmux, zellij, herdr, wezterm)", name)
}

// DetectActive detects which multiplexer is currently running in the active terminal environment.
func DetectActive() (Multiplexer, error) {
	// First priority: check explicitly active multiplexer environments.
	// Order: tmux -> zellij -> herdr (env only) -> wezterm -> herdr (server fallback).
	for _, name := range []string{"tmux", "zellij"} {
		if m, ok := registry[name]; ok && m.Available() && m.DetectActive() {
			return m, nil
		}
	}
	if m, ok := registry["herdr"]; ok && m.Available() {
		if ed, ok := m.(envActiveDetector); ok && ed.detectEnvActive() {
			return m, nil
		}
	}
	if m, ok := registry["wezterm"]; ok && m.DetectActive() {
		if !m.Available() {
			return nil, fmt.Errorf("multiplexer %q is active in the environment, but is not installed or available on PATH", m.Name())
		}
		return m, nil
	}
	if m, ok := registry["herdr"]; ok && m.Available() && m.DetectActive() {
		return m, nil
	}

	return nil, fmt.Errorf("not running inside a supported terminal multiplexer (tmux, zellij, herdr, wezterm)")
}

// DetectOrGet resolves multiplexer by name or auto-detects if "auto" / empty.
func DetectOrGet(name string) (Multiplexer, error) {
	if name == "" || name == "auto" {
		return DetectActive()
	}
	return Get(name)
}
