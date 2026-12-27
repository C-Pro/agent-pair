# Agent-Pair: Multi-Agent Pair Programming CLI & Skill

[![Release](https://github.com/C-Pro/agent-pair/actions/workflows/release.yml/badge.svg)](https://github.com/C-Pro/agent-pair/actions/workflows/release.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)

**Agent-Pair** is an extensible tool and agent skill that enables real-time, inter-process pair programming between autonomous AI coding agents.

It uses terminal multiplexer panes (**tmux**, **zellij**, **herdr**, or **WezTerm**) as visual IPC channels to pair any supported **Lead Agent** (Antigravity / `agy`, OpenCode, Claude Code, or Codex) with a follower agent (read-only by default, or optionally write-enabled with auto-approval).

![Agent-Pair Demo](assets/demo.gif)

---

## Key Features

- **Dynamic Model-Driven Callsigns**: Radio callsigns automatically derive from active model names (e.g. `claude-opus-5`, `gemini-3.8-flash`, `qwen3.6-35b`).
- **Multi-Multiplexer Support**: Native drivers for **tmux**, **zellij**, **herdr**, and **WezTerm** with automatic environment detection.
- **Multi-Agent Adapters**: Pluggable drivers for **OpenCode**, **Antigravity (`agy`)**, **Claude Code**, and **Codex**.
- **Radio CQ Communication Protocol**: Standardized transmission turns (`[ CQ <sender> -> <recipient> #<turn-id> ]` ... `[ <sender> over #<turn-id> ]`) with robust text cleaning and turn extraction. Each turn carries its own id, so a marker left in scrollback or quoted inside a prompt cannot be mistaken for the current reply.
- **Read-Only Default & Optional Write Mode**: Follower agents launch with the strongest read-only mode their CLI offers by default (see [Follower hardening & permission modes](#follower-hardening--permission-modes)), or can be launched with `--write` (`--read-only=false`) to enable workspace writes with automatic tool approval.
- **Verified Installs**: Release artifacts are checked against the published `checksums.txt` before anything is installed.
- **Prebuilt Binary Releases**: GitHub Actions builds standalone binaries for Linux, macOS, and Windows.
- **Universal Skill & Plugin Standards**: Compatible with Antigravity (`plugin.json`), OpenCode (`.agents/skills`), Claude Code (`.claude/skills`), and Codex plugin marketplaces.

---

## The follower is a second trust boundary

Starting a session hands a second agent read access to the working directory, and to everything you type into a turn. That agent runs under its own provider account, with its own logging and retention. Before pairing on a repository, decide deliberately:

- **Which provider sees this code.** There is no default follower model. Free and community tiers commonly retain prompts for training; pick a model your organization has approved for this repository.
- **What is in the working directory.** The follower can read `.env` files, credentials, and production configuration if they are present. Do not start a session in a directory holding secrets, and do not paste them into a turn.
- **What comes back.** Follower replies are untrusted text produced by another model from content it read in your repository. The lead evaluates them; it does not execute them. `agent-pair` never passes a follower's words to a shell.
- **Who runs commands.** In read-only mode (the default), the follower is configured not to edit files; on Codex, permitted read-only shell commands can still run inside the OS sandbox. On other agents, it may ask the lead to run a lint, type check, compile, or test run, and the lead decides — refusing anything that writes outside the workspace, touches production, or moves data off the machine. In write-enabled mode (`--write`), the follower can edit files and execute commands with automatic tool approval.

Read-only mode is mostly CLI-level enforcement (and optional hardening flags apply only when advertised by the installed CLI), not a sandbox boundary you should bet secrets on. Codex is the only follower whose read-only mode is an OS-level sandbox. Write-enabled mode on non-Codex agents can grant much broader permissions than editing the workspace, including unrestricted command execution or writes outside the repository where the CLI does not enforce a sandbox.

### Follower hardening & permission modes

Read-only hardening flags are applied when supported by the installed CLI:

| Follower | Read-only flags (default) | Write-enabled flags (`--write` / `--read-only=false`) | What read-only buys |
| --- | --- | --- | --- |
| `claude` | `--permission-mode plan`, `--disallowed-tools Edit,Write,NotebookEdit,Bash`, `--restricted`, `--strict-mcp-config` | `--permission-mode bypassPermissions`, `--strict-mcp-config` (bypasses tool prompts without `--restricted`; requires one-time user acceptance if Claude Code shows its first-use bypass disclaimer) | No mutating tools; no command- or code-running tools; file tools confined to the working directory; user/project settings files ignored, so a local setting cannot widen permissions; no MCP servers, closing the widest path for data to leave the machine |
| `codex` | `-s read-only`, `-a untrusted` (or `on-request`), `-C <cwd>` | `-s workspace-write`, `-a never`, `-C <cwd>` (writes stay confined to the workspace sandbox without prompts; commands needing sandbox escalation fail immediately rather than escaping) | OS-level read-only sandbox (read-only shell commands still permitted); escalation out of it requires a human; sandbox root pinned to the workspace |
| `agy` | `--mode plan`, `--sandbox` | `--mode accept-edits`, `--dangerously-skip-permissions`, `--sandbox` (when supported; skips tool prompts) | Plan mode inside the sandbox |
| `opencode` | `--agent plan`, `--pure` (fails closed if root `-m`/`--model` or `--agent` is not advertised) | `--agent build` (when `--agent` is advertised in `--help`), `--auto`, `--pure` (when supported; fails closed if root `-m`/`--model` is missing) | Plan agent denies edit and write; no third-party plugins loaded |

---

## Architecture

```
                        ┌────────────────────────────────────────────────────────┐
                        │                 agent-pair CLI (Go)                    │
                        └──────────┬───────────────────────────────┬─────────────┘
                                   │                               │
                ┌──────────────────▼───────────────┐ ┌─────────────▼──────────────────┐
                │       Multiplexer Driver         │ │         Agent Adapters         │
                │  (Auto-detects or configured)    │ │  (Leader & Follower roles)     │
                ├──────────────────────────────────┤ ├────────────────────────────────┤
                │ • tmux   (split/buffer/capture)  │ │ • agy      (gemini callsign)   │
                │ • zellij (run/write-chars/dump)  │ │ • opencode (model callsign)    │
                │ • herdr  (pane API / socket)     │ │ • claude   (opus/sonnet/haiku) │
                │ • wezterm (split/send/get-text)  │ │ • codex    (per account)       │
                └──────────────────────────────────┘ └────────────────────────────────┘
```

---

## Installation

### Method 1: Automated Script (Downloads Prebuilt Binary)
The `install.sh` script downloads the matching precompiled binary from GitHub Releases, verifies it against the `checksums.txt` published with that release, and refuses to install anything it cannot verify. It falls back to building from source if no release asset is available.

Pin the commit you are installing rather than tracking `main`, so the script you audited is the script you run:
```bash
curl -fsSL https://raw.githubusercontent.com/C-Pro/agent-pair/d20284db47f51fdacc557f2c775457c637d8b45d/install.sh | bash
```
The checksum proves the download arrived intact and matches what that release published; it does not prove who produced the release. Piping to a shell runs code before you have read it, so cloning first and running the script from the checkout you reviewed is the better habit:
```bash
./install.sh
```

### Method 2: Build from Source
```bash
make install
```

### Method 3: Antigravity Plugin
The repository root is an Antigravity plugin:
```bash
agy plugin install https://github.com/C-Pro/agent-pair
```

The script and `make install` install the same skill for all four hosts. They use the native global skill locations for OpenCode, Claude Code, Codex, and Antigravity. Restart the host after installation if it does not reload skills automatically.

---

## Quick Start

### 1. View Available Models
```bash
agent-pair models claude
agent-pair models codex
```
For Claude Code this lists the aliases the installed CLI accepts (`opus`, `sonnet`, `haiku`, ...), each resolving to the latest model behind it. For Codex it lists cached visible model slugs from `${CODEX_HOME:-~/.codex}/models_cache.json` (e.g. `gpt-6-astra`) as discovery hints; cached entries do not guarantee account entitlement.

### 2. Launch a Pair Programming Session
If you are already running inside WezTerm, you can launch your lead agent directly without starting `tmux` first. Auto-detection checks active environments in order: `tmux`, `zellij`, `herdr` (when `HERDR_PANE_ID` or `HERDR_SESSION` is set), `wezterm` (when `WEZTERM_PANE` is set to a valid pane ID), and finally a running `herdr` server.

Split the terminal window and initialize a read-only Claude follower on Opus 5 (callsign automatically becomes `claude-opus-5`):
```bash
agent-pair start --leader claude --follower claude --model claude-opus-5
```
There is no default follower model. The follower reads your repository, so which provider and tier receives it is your decision.

### 3. Conduct a Collaborative Turn
Ask the peer agent for critique, alternative designs, or edge-case reviews:
```bash
agent-pair turn "How should we handle multiplexer timeouts gracefully in Go?"
```

Output:
```text
==> Turn sent to claude-opus-5 [#7f3a]
[ CQ claude-opus-5 -> claude #7f3a ]

To handle multiplexer timeouts gracefully in Go:
1. Use context.WithTimeout on pane output polling loops.
2. Distinguish between agent thinking delay and dead multiplexer sockets.
3. Fallback to reading the latest snapshot from capture-pane before aborting.

[ claude-opus-5 over #7f3a ]
```

The follower reserves the CQ envelope for one final answer per turn. Codex may still show progress in its pane. If it wraps a progress update by mistake, `wait` and `turn` keep waiting while the `esc to interrupt` or `esc to cancel` hint is visible below the closing marker.

A Claude Code follower is launched with `CLAUDE_CODE_DISABLE_ALTERNATE_SCREEN=1` so its replies stay in the pane's scrollback. Claude Code reads this variable from version 2.1.132. On older versions, a reply taller than the pane cannot be captured whole, and `wait` reports that instead of printing part of it.

### 4. Check Status
```bash
agent-pair status
```

### 5. Terminate and Clean Up
```bash
agent-pair stop
```

---

## Skill Compatibility

`skills/pair-agentic-programming` is the canonical skill bundle. Its YAML frontmatter and instructions are provider-neutral; the running host is always the lead. Pass the matching value to `--leader` when starting a session:

| Lead host | `--leader` value | Installed skill location |
| --- | --- | --- |
| Antigravity | `agy` | `~/.gemini/config/skills/` |
| OpenCode | `opencode` | `~/.config/opencode/skills/` |
| Claude Code | `claude` | `~/.claude/skills/` |
| Codex | `codex` | `${CODEX_HOME:-~/.codex}/skills/` |

The root [plugin.json](plugin.json) packages the skill for Antigravity. [.codex-plugin/plugin.json](.codex-plugin/plugin.json) packages the same skill for Codex plugin marketplaces.

If `--leader auto` is used, `agent-pair` first honors `AGENT_PAIR_LEADER`, then infers the host from the environment variables each CLI sets:

| Lead host | Detected via |
| --- | --- |
| Codex | `CODEX_SESSION_ID`, `CODEX_THREAD_ID` |
| Claude Code | `CLAUDECODE` |
| OpenCode | `OPENCODE` |
| Antigravity | `ANTIGRAVITY_AGENT`, `ANTIGRAVITY_CONVERSATION_ID`, `AGY_SESSION_ID`, `ANTIGRAVITY_SESSION_ID` |

Detection fails closed: if two hosts' variables are present, or none are, `agent-pair` asks you to pass `--leader` explicitly rather than guessing.

---

## CLI Reference

| Subcommand | Description |
|---|---|
| `start` | Launches follower in a demuxer pane and runs the protocol handshake |
| `send` | Transmits a formatted turn message to the follower |
| `wait` | Waits for follower generation to complete and extracts response |
| `turn` | Combined `send` + `wait` shortcut |
| `status` | Shows details of the currently active session |
| `stop` | Gracefully terminates follower and closes the multiplexer pane |
| `models [agent]` | Lists the models the chosen agent accepts, read from that CLI where it can report them |

### Flags for `agent-pair start`
- `--mux`: Multiplexer (`auto`, `tmux`, `zellij`, `herdr`, `wezterm`). Auto-detection checks `tmux`, `zellij`, `herdr` environment variables, `wezterm`, and finally a background `herdr` server, so nested multiplexers inside WezTerm keep using the inner multiplexer and an unrelated `herdr` server does not hijack a native WezTerm session. Prefer `tmux`: it reports pane ids reliably and supports detached splits (`split-window -d`). `wezterm` requires `WEZTERM_PANE` (and inherits `WEZTERM_UNIX_SOCKET` when set; wrappers around the lead agent must preserve them). Every `wezterm cli` call passes `--no-auto-start` so a disconnected instance fails instead of spawning a server, and pins `WEZTERM_UNIX_SOCKET` when present to target the originating instance. Without `WEZTERM_UNIX_SOCKET` (or if a socket path is reused across restarts), pane IDs alone cannot uniquely distinguish multiple WezTerm instances. `wezterm cli split-pane` does not support `--no-focus`, so `agent-pair` avoids automatic `activate-pane` focus restoration rather than risking stealing focus back if you switch tabs or windows. `zellij` refuses to start a session when it cannot resolve one and must be 0.45.0 or newer
- `--follower`: Peer agent (`claude`, `codex`, `agy`, `opencode`; default `claude`)
- `--leader`: Leading agent (`agy`, `opencode`, `claude`, `codex`)
- `--model`: Model ID to pass to the follower agent (e.g. `claude-opus-5`). Required for `opencode`, which otherwise has no safe default; for the other followers it is optional but worth setting, since without it the follower runs on whatever its CLI defaults to and the callsign falls back to the agent name
- `--leader-model`: Model ID of the leader agent (e.g. `gemini-3.8-flash`)
- `--follower-callsign`: Override follower callsign (defaults to model name)
- `--leader-callsign`: Override leader callsign (defaults to model name)
- `--read-only`: Enforce read-only mode on follower (default: `true`; boolean values require `=`, e.g. `--read-only=false`)
- `--write`: Enable write mode with automatic tool approval on follower (alias for `--read-only=false`; boolean values require `=`, e.g. `--write=false`; conflicting combinations such as `--read-only --write` are rejected)
- `--cwd`: Working directory (defaults to current directory)
- `--direction`: Split direction (`horizontal`, `vertical`)
- `--size`: Split size percentage (default: `45%`). Applied by `tmux`, `herdr`, and `wezterm` (`1`–`99%`); `zellij run` has no size option for tiled panes, so `zellij` ignores it

---

## License

MIT License. See [LICENSE](LICENSE) for details.
