package mcpserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"go-ssh/internal/conn"
	"go-ssh/internal/transfer"
)

// MaxFileSize is the largest file that can be transferred.
const MaxFileSize = 10 << 20

const (
	defaultWait   = 30 * time.Second
	maxWait       = 10 * time.Minute
	interruptWait = 5 * time.Second
	keysWait      = 5 * time.Second
)

const instructions = `go-ssh is an SSH client with a window that the user is looking at. These tools use the SSH connections the user has open in it. Call list_connections first to get the ids.

run_command types the command into the terminal of that connection, in the shell session the user sees and can type into. The working directory, variables and the user (for example a root shell) carry over from one command to the next, and from what the user did there. Only one command runs at a time per connection. Avoid full-screen and interactive programs (vim, less, top); use options such as --no-pager and -y. If a command of run_command still waits for input, such as a pager or a question, answer it with send_keys. If a command asks for a password, the user can type it in the terminal.`

// tools implements the MCP tools.
type tools struct {
	reg      *conn.Registry
	activity Activity
}

func (t *tools) server() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "go-ssh", Title: "go-ssh", Version: version()},
		&mcp.ServerOptions{Instructions: instructions, Capabilities: &mcp.ServerCapabilities{}})
	no := false
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_connections",
		Description: "List the SSH connections that are open in go-ssh, with the ids the other tools take.",
		Annotations: readOnly,
	}, t.list)
	mcp.AddTool(s, &mcp.Tool{
		Name: "run_command",
		Description: "Run a command in the open terminal session of a connection and return its output and exit code. " +
			"stdout and stderr are combined, as on a terminal. cd and variables last for later commands. " +
			"If the command takes longer than wait_seconds it goes on running; use command_status to wait for it or interrupt_command to stop it.",
	}, t.run)
	mcp.AddTool(s, &mcp.Tool{
		Name:        "command_status",
		Description: "Wait for the command last started with run_command on a connection, and return its output so far, or its final output and exit code.",
		Annotations: readOnly,
	}, t.status)
	mcp.AddTool(s, &mcp.Tool{
		Name:        "interrupt_command",
		Description: "Press Ctrl-C in the terminal while a command started with run_command is running.",
	}, t.interrupt)
	mcp.AddTool(s, &mcp.Tool{
		Name: "send_keys",
		Description: "Type text and press keys in the terminal while a command started with run_command is running, " +
			"for example q to leave a pager, y and enter to answer a question, or space to page on. " +
			"Returns the output as command_status does.",
	}, t.sendKeys)
	mcp.AddTool(s, &mcp.Tool{
		Name: "upload_file",
		Description: "Write a file on the server of a connection, up to 10 MiB. It is written as the login user, also when the terminal is in a root shell. " +
			"The folder must exist. An existing file is only replaced with overwrite set, and keeps its permissions.",
	}, t.upload)
	mcp.AddTool(s, &mcp.Tool{
		Name: "download_file",
		Description: "Read a file from the server of a connection, up to 10 MiB, as the login user. " +
			"The first part of the result says the size and whether the second part is the text of the file or base64.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &no},
	}, t.download)
	return s
}

type listOut struct {
	Connections []connInfo `json:"connections"`
}

type connInfo struct {
	ID      string `json:"id" jsonschema:"id to pass to the other tools"`
	Name    string `json:"name" jsonschema:"name the user gave the connection, or user@host"`
	User    string `json:"user" jsonschema:"login user; the terminal may be in a shell of another user"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
	Running bool   `json:"running" jsonschema:"a command of run_command is running"`
}

func (t *tools) list(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, listOut, error) {
	out := listOut{Connections: []connInfo{}}
	for _, o := range t.reg.List() {
		out.Connections = append(out.Connections, connInfo{ID: o.ID, Name: o.Name, User: o.User, Host: o.Host, Port: o.Port, Running: o.Conn.Running()})
	}
	return nil, out, nil
}

// find returns the open connection with the given id.
func (t *tools) find(id string) (conn.Open, error) {
	o, ok := t.reg.Get(strings.TrimSpace(id))
	if !ok {
		return o, fmt.Errorf("no open connection has the id %q; list_connections lists them", id)
	}
	return o, nil
}

type runIn struct {
	Connection string `json:"connection" jsonschema:"id of the connection"`
	Command    string `json:"command" jsonschema:"shell command, may have several lines"`
	Wait       *int   `json:"wait_seconds,omitempty" jsonschema:"how long to wait for the command to end, 0 to 600, default 30"`
}

func (t *tools) run(ctx context.Context, _ *mcp.CallToolRequest, in runIn) (*mcp.CallToolResult, any, error) {
	o, err := t.find(in.Connection)
	if err != nil {
		return nil, nil, err
	}
	wait, err := waitTime(in.Wait)
	if err != nil {
		return nil, nil, err
	}
	res, err := o.Conn.Run(ctx, in.Command, wait)
	return runResult(res, err)
}

type statusIn struct {
	Connection string `json:"connection" jsonschema:"id of the connection"`
	Wait       *int   `json:"wait_seconds,omitempty" jsonschema:"how long to wait for the command to end, 0 to 600, default 30"`
}

func (t *tools) status(ctx context.Context, _ *mcp.CallToolRequest, in statusIn) (*mcp.CallToolResult, any, error) {
	o, err := t.find(in.Connection)
	if err != nil {
		return nil, nil, err
	}
	wait, err := waitTime(in.Wait)
	if err != nil {
		return nil, nil, err
	}
	res, err := o.Conn.Wait(ctx, wait)
	return runResult(res, err)
}

type interruptIn struct {
	Connection string `json:"connection" jsonschema:"id of the connection"`
}

func (t *tools) interrupt(ctx context.Context, _ *mcp.CallToolRequest, in interruptIn) (*mcp.CallToolResult, any, error) {
	o, err := t.find(in.Connection)
	if err != nil {
		return nil, nil, err
	}
	res, err := o.Conn.Interrupt(ctx, interruptWait)
	return runResult(res, err)
}

type sendKeysIn struct {
	Connection string   `json:"connection" jsonschema:"id of the connection"`
	Text       string   `json:"text,omitempty" jsonschema:"text to type as it is; a line break is Enter"`
	Keys       []string `json:"keys,omitempty" jsonschema:"keys to press after the text, in order: enter, tab, escape, backspace, space, delete, up, down, left, right, home, end, page_up, page_down, f1 to f12, ctrl-a to ctrl-z"`
	Wait       *int     `json:"wait_seconds,omitempty" jsonschema:"how long to wait for the command to end, 0 to 600, default 5"`
}

func (t *tools) sendKeys(ctx context.Context, _ *mcp.CallToolRequest, in sendKeysIn) (*mcp.CallToolResult, any, error) {
	o, err := t.find(in.Connection)
	if err != nil {
		return nil, nil, err
	}
	wait := keysWait
	if in.Wait != nil {
		if wait, err = waitTime(in.Wait); err != nil {
			return nil, nil, err
		}
	}
	res, err := o.Conn.SendKeys(ctx, in.Text, in.Keys, wait)
	return runResult(res, err)
}

func waitTime(sec *int) (time.Duration, error) {
	if sec == nil {
		return defaultWait, nil
	}
	if *sec < 0 || *sec > int(maxWait/time.Second) {
		return 0, fmt.Errorf("wait_seconds must be between 0 and %d", int(maxWait/time.Second))
	}
	return time.Duration(*sec) * time.Second, nil
}

// runResult puts how the command ended on the first line and its output
// below. A command that fails is no error of the tool.
func runResult(r conn.RunResult, err error) (*mcp.CallToolResult, any, error) {
	if err != nil {
		if errors.Is(err, conn.ErrClosed) && r.Output != "" {
			err = fmt.Errorf("%w while the command ran. Its output so far:\n%s", err, r.Output)
		}
		return nil, nil, err
	}
	var head string
	switch r.State {
	case conn.RunExited:
		head = fmt.Sprintf("[exit code %d]", r.ExitCode)
	case conn.RunRunning:
		head = "[still running, output so far; use command_status or interrupt_command]"
	case conn.RunPrompt:
		head = "[no exit code: the terminal shows a prompt again, because the command was interrupted, could not be parsed, or opened another shell or an interactive program]"
	}
	return text(head + "\n" + r.Output), nil, nil
}

func text(parts ...string) *mcp.CallToolResult {
	r := &mcp.CallToolResult{}
	for _, p := range parts {
		r.Content = append(r.Content, &mcp.TextContent{Text: p})
	}
	return r
}

type uploadIn struct {
	Connection string `json:"connection" jsonschema:"id of the connection"`
	Path       string `json:"path" jsonschema:"file to write on the server: absolute, or relative to the home folder of the login user"`
	Content    string `json:"content" jsonschema:"content of the file"`
	Encoding   string `json:"encoding,omitempty" jsonschema:"how content is encoded: text (default) or base64"`
	Overwrite  bool   `json:"overwrite,omitempty" jsonschema:"replace an existing file"`
}

func (t *tools) upload(ctx context.Context, _ *mcp.CallToolRequest, in uploadIn) (*mcp.CallToolResult, any, error) {
	o, err := t.find(in.Connection)
	if err != nil {
		return nil, nil, err
	}
	p, err := remotePath(in.Path)
	if err != nil {
		return nil, nil, err
	}
	data := []byte(in.Content)
	switch in.Encoding {
	case "", "text":
	case "base64":
		if data, err = base64.StdEncoding.DecodeString(in.Content); err != nil {
			return nil, nil, fmt.Errorf("content is not valid base64: %w", err)
		}
	default:
		return nil, nil, fmt.Errorf("unknown encoding %q; use text or base64", in.Encoding)
	}
	if len(data) > MaxFileSize {
		return nil, nil, fmt.Errorf("the file has %d bytes, the limit is %d", len(data), MaxFileSize)
	}
	fs, err := o.Conn.FS(ctx)
	if err != nil {
		return nil, nil, err
	}
	st, err := fs.Stat(ctx, p)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot look at %s: %s", p, transfer.Describe(err))
	}
	switch {
	case st.IsDir:
		return nil, nil, fmt.Errorf("%s is a folder", p)
	case st.Exists && !in.Overwrite:
		return nil, nil, fmt.Errorf("%s exists already; set overwrite to replace it", p)
	}
	if err := transfer.Upload(ctx, fs, bytes.NewReader(data), int64(len(data)), p, nil); err != nil {
		t.activity(o.Name, "An MCP agent could not upload "+p, true)
		return nil, nil, fmt.Errorf("cannot write %s: %s", p, transfer.Describe(err))
	}
	t.activity(o.Name, "An MCP agent uploaded "+p, false)
	return text(fmt.Sprintf("Wrote %d bytes to %s.", len(data), p)), nil, nil
}

type downloadIn struct {
	Connection string `json:"connection" jsonschema:"id of the connection"`
	Path       string `json:"path" jsonschema:"file to read on the server: absolute, or relative to the home folder of the login user"`
}

func (t *tools) download(ctx context.Context, _ *mcp.CallToolRequest, in downloadIn) (*mcp.CallToolResult, any, error) {
	o, err := t.find(in.Connection)
	if err != nil {
		return nil, nil, err
	}
	p, err := remotePath(in.Path)
	if err != nil {
		return nil, nil, err
	}
	fs, err := o.Conn.FS(ctx)
	if err != nil {
		return nil, nil, err
	}
	data, err := transfer.ReadFile(ctx, fs, p, MaxFileSize)
	if errors.Is(err, transfer.ErrTooLarge) {
		return nil, nil, fmt.Errorf("%s is larger than the limit of %d bytes", p, MaxFileSize)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("cannot read %s: %s", p, transfer.Describe(err))
	}
	t.activity(o.Name, "An MCP agent downloaded "+p, false)
	if utf8.Valid(data) && bytes.IndexByte(data, 0) < 0 {
		return text(fmt.Sprintf("%s, %d bytes, text:", p, len(data)), string(data)), nil, nil
	}
	return text(fmt.Sprintf("%s, %d bytes, base64:", p, len(data)), base64.StdEncoding.EncodeToString(data)), nil, nil
}

// remotePath checks a path from an agent. Relative paths, and those with a
// leading ~/, are below the home folder, where the server starts.
func remotePath(p string) (string, error) {
	if strings.TrimSpace(p) == "" || strings.ContainsAny(p, "\x00\r\n") {
		return "", errors.New("path is empty or has a line break")
	}
	if strings.HasSuffix(p, "/") {
		return "", fmt.Errorf("%s is a folder; give the path of a file", p)
	}
	p = strings.TrimPrefix(p, "~/")
	if path.IsAbs(p) {
		return path.Clean(p), nil
	}
	// Not just p, which could look like an option.
	return "./" + path.Clean(p), nil
}
