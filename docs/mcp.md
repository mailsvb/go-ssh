[← Back to README](../README.md)

# MCP server for AI agents

go-ssh can let AI agents work on your servers through the sessions you have
open. It has a built-in server for the
[Model Context Protocol](https://modelcontextprotocol.io) (MCP). Agents need
no login of their own, and go-ssh does not give them your stored passwords or
keys. The server is **off by default**, and it is not available on phones and
tablets.

## Setup

1. Open the gear on the connect screen and choose **MCP server**.
2. Turn on **Enable MCP server** and press **Save**.
3. Press **Copy URL** and add the URL to your agent as an HTTP server
   ("streamable HTTP"). For Claude Code:

```bash
claude mcp add --transport http go-ssh http://127.0.0.1:8000/<path>
```

The server runs while go-ssh is open and unlocked.

| Setting | Default | Meaning |
|---|---|---|
| Enable MCP server | off | Turning it on makes a new random path for the URL. |
| Listen on all interfaces | off | Off: only programs on this computer can connect. On: other computers can too. |
| Port | 8000 | Any free port from 1 to 65535. |

The path stays the same across restarts, so you set up an agent once. **New
path** replaces it at once; the old URL then stops working.

## Security

> [!WARNING]
> Treat the URL like a password. Whoever has it can run any command in your
> open sessions, also in a root shell you opened there.

- The random path (128 bits) is the only protection. Any other path gets
  `404`, and so do requests from web pages.
- The server speaks plain `http`. With **Listen on all interfaces** on,
  anyone who can read the network traffic sees the URL, the commands and their
  output. Use it only in a network you trust. `https` is planned.
- go-ssh does not ask before a command runs. If you want to confirm each one,
  set that up in your agent.
- Agents only reach connections that are open. Closing a tab ends the access
  to it, and go-ssh never opens a connection for an agent. A session that
  [reconnects](usage.md#lost-connections) gets a new id, as its shell is a new
  one.
- Closing the window does not stop the server: go-ssh
  [runs on in the background](usage.md#running-in-the-background) until you
  choose **Exit** in the menu of its icon.

## What agents can do

| Tool | What it does |
|---|---|
| `list_connections` | Lists the open connections with the id the other tools need. |
| `run_command` | Runs a command in the terminal and returns its output and exit code. Waits 30 seconds unless told otherwise, at most 10 minutes. |
| `command_status` | Waits for a command that takes longer, and returns its output. |
| `interrupt_command` | Presses Ctrl-C. |
| `send_keys` | Types text and presses keys, such as `q` or Enter, while a command of the agent runs. |
| `upload_file` | Writes a file on the server. Replaces an existing one only when asked to. |
| `download_file` | Reads a file from the server. |

### Commands

A command is typed into the shell of the tab, so you see it and its output.
The folder, variables and the user carry over: after you type `sudo -i`, the
agent works as root too. If a command asks for something, such as a password,
you can type it.

- One command runs at a time in each tab.
- When a command waits for input, such as a pager or a yes/no question, the
  agent can answer it with `send_keys`. This works only while a command the
  agent started is running, never at your prompt or in a program you opened.
- go-ssh refuses to type when another program has the terminal, such as
  `vim`, `less` or a script. The same goes for `ssh` to another server or
  `docker exec` inside the tab.
- Text you have typed but not entered is cleared when a command comes in.
- A command that is interrupted or opens another shell may have no exit code.
- Supported shells are sh, bash, zsh, dash, ash, ksh, mksh, yash and fish.
- Agents get the output as plain text, up to about 100 KB. Longer output keeps
  its start and end. The terminal shows all of it.

### Files

The content of a file travels in the request, up to 10 MiB, as text or base64.
Agents have no access to the files of your computer. Transfers run as the login
user, even when the terminal is in a root shell. A note in the tab bar
tells you about each one.

## Settings in the config file

The settings stay on this device and are not synced. They are kept in the
[encrypted config file](configuration.md). There is no `mcp:` block while the
defaults are in use:

```yaml
mcp:
  enabled: true
  all_interfaces: true        # only if on
  port: 9000                  # only if not 8000
  path: /0f3c…                # random, the secret part of the URL
```
