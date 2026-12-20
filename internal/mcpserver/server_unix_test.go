//go:build !windows

package mcpserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"go-ssh/internal/config"
	"go-ssh/internal/conn"
	"go-ssh/internal/sshclient"
	"go-ssh/internal/sshclient/sshtest"
)

// testEnv is an MCP server with one connection to a server with a shell.
type testEnv struct {
	srv  *Server
	reg  *conn.Registry
	cn   *conn.Conn
	id   string
	home string

	mu   sync.Mutex
	acts []string
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func start(t *testing.T, sftp bool) *testEnv {
	t.Helper()
	e := &testEnv{reg: &conn.Registry{}, home: t.TempDir()}
	s := config.MCPSettings{Enabled: true, Port: freePort(t), Path: config.NewMCPPath()}
	srv, err := Start(s, e.reg, func(name, msg string, isErr bool) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.acts = append(e.acts, name+": "+msg)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	e.srv = srv

	ssh := sshtest.NewWith(t, sshtest.Options{Password: "pw", SFTP: sftp, LocalShell: true, Shell: []string{"bash", "--norc"},
		Env: []string{"HOME=" + e.home, "HISTFILE=/dev/null"}})
	c, err := sshclient.Dial(t.Context(), sshclient.Params{Host: "127.0.0.1", Port: ssh.Port, User: sshtest.User, Password: "pw"},
		func(sshclient.HostKeyRequest) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	e.cn = conn.New(c, conn.Login{User: sshtest.User})
	t.Cleanup(e.cn.Close)
	e.id = e.reg.Add(e.cn, conn.Meta{Name: "web", User: sshtest.User, Host: "127.0.0.1", Port: ssh.Port})
	return e
}

func (e *testEnv) openShell(t *testing.T) {
	t.Helper()
	if _, err := e.cn.Shell(80, 24, io.Discard); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
}

func (e *testEnv) client(t *testing.T) *mcp.ClientSession {
	t.Helper()
	cl := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := cl.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: e.srv.URL()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

type args = map[string]any

// call returns the text parts of a tool's result.
func call(t *testing.T, cs *mcp.ClientSession, tool string, a args) (parts []string, isErr bool) {
	t.Helper()
	r, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: a})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	for _, c := range r.Content {
		parts = append(parts, c.(*mcp.TextContent).Text)
	}
	return parts, r.IsError
}

func TestTools(t *testing.T) {
	e := start(t, true)
	cs := e.client(t)
	ok := func(tool string, a args) string {
		t.Helper()
		p, isErr := call(t, cs, tool, a)
		if isErr {
			t.Fatalf("%s %v: %q", tool, a, p)
		}
		return strings.Join(p, "\n")
	}
	fails := func(want, tool string, a args) {
		t.Helper()
		if p, isErr := call(t, cs, tool, a); !isErr || !strings.Contains(strings.Join(p, "\n"), want) {
			t.Errorf("%s %v: %v %q, want error %q", tool, a, isErr, p, want)
		}
	}

	lt, err := cs.ListTools(t.Context(), nil)
	if err != nil || len(lt.Tools) != 7 {
		t.Fatalf("tools: %+v, %v", lt, err)
	}
	if got := ok("list_connections", nil); !strings.Contains(got, `"id":"1"`) || !strings.Contains(got, `"name":"web"`) || strings.Contains(got, "pw") {
		t.Errorf("list: %s", got)
	}
	fails("no open connection", "run_command", args{"connection": "9", "command": "id"})
	fails("not open yet", "run_command", args{"connection": e.id, "command": "id"})
	e.openShell(t)

	if got := ok("run_command", args{"connection": e.id, "command": "cd / && pwd; false"}); got != "[exit code 1]\n/" {
		t.Errorf("run: %q", got)
	}
	if got := ok("run_command", args{"connection": e.id, "command": "pwd"}); got != "[exit code 0]\n/" {
		t.Errorf("run: %q", got)
	}
	if got := ok("run_command", args{"connection": e.id, "command": "echo a; sleep 2; echo b", "wait_seconds": 1}); !strings.HasPrefix(got, "[still running") || !strings.HasSuffix(got, "\na") {
		t.Errorf("long command: %q", got)
	}
	if got := ok("list_connections", nil); !strings.Contains(got, `"running":true`) {
		t.Errorf("list: %s", got)
	}
	fails("still running", "run_command", args{"connection": e.id, "command": "id"})
	if got := ok("command_status", args{"connection": e.id}); got != "[exit code 0]\na\nb" {
		t.Errorf("status: %q", got)
	}
	fails("no command", "interrupt_command", args{"connection": e.id})
	fails("no command", "send_keys", args{"connection": e.id, "text": "q"})
	if got := ok("run_command", args{"connection": e.id, "command": "read -p 'name? ' x; echo hello $x", "wait_seconds": 1}); got != "[still running, output so far; use command_status or interrupt_command]\nname?" {
		t.Errorf("question: %q", got)
	}
	fails("unknown key", "send_keys", args{"connection": e.id, "keys": []string{"hyper"}})
	if got := ok("send_keys", args{"connection": e.id, "text": "ann", "keys": []string{"enter"}}); got != "[exit code 0]\nname? ann\nhello ann" {
		t.Errorf("send_keys: %q", got)
	}
	// Ctrl-C only gives an exit code once the program runs: a shell that is
	// still about to start it goes back to its prompt instead.
	got := ok("run_command", args{"connection": e.id, "command": "sh -c 'echo up; exec sleep 60'", "wait_seconds": 0})
	for deadline := time.Now().Add(10 * time.Second); !strings.HasSuffix(got, "\nup"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("not started: %q", got)
		}
		got = ok("command_status", args{"connection": e.id, "wait_seconds": 0})
	}
	if got := ok("interrupt_command", args{"connection": e.id}); !strings.Contains(got, "exit code 130") {
		t.Errorf("interrupt: %q", got)
	}
	fails("between 0 and 600", "run_command", args{"connection": e.id, "command": "id", "wait_seconds": 601})

	e.cn.Close()
	time.Sleep(50 * time.Millisecond)
	if got := ok("list_connections", nil); got != `{"connections":[]}` {
		t.Errorf("list after the end: %s", got)
	}
}

func TestFiles(t *testing.T) {
	for _, sftp := range []bool{true, false} {
		t.Run(fmt.Sprint("sftp=", sftp), func(t *testing.T) {
			e := start(t, sftp)
			cs := e.client(t)
			dir := t.TempDir()
			p := filepath.Join(dir, "a b.txt")
			up := func(a args) (string, bool) {
				t.Helper()
				a["connection"] = e.id
				parts, isErr := call(t, cs, "upload_file", a)
				return strings.Join(parts, ""), isErr
			}
			down := func(p string) ([]string, bool) {
				t.Helper()
				return call(t, cs, "download_file", args{"connection": e.id, "path": p})
			}

			const txt = "line ü\r\n\ttab, no newline at the end"
			if m, bad := up(args{"path": p, "content": txt}); bad {
				t.Fatal(m)
			}
			if got, _ := os.ReadFile(p); string(got) != txt {
				t.Fatalf("file %q", got)
			}
			if got, bad := down(p); bad || len(got) != 2 || got[1] != txt || !strings.HasSuffix(got[0], "text:") {
				t.Errorf("download %q", got)
			}
			os.Chmod(p, 0o750)
			if m, bad := up(args{"path": p, "content": "x"}); !bad || !strings.Contains(m, "exists already") {
				t.Errorf("overwrite: %q", m)
			}
			// Binary, close to the limit.
			bin := bytes.Repeat([]byte{0, 1, 0xff, 0xfe, 'a'}, MaxFileSize/5)
			b64 := base64.StdEncoding.EncodeToString(bin)
			if m, bad := up(args{"path": p, "content": b64, "encoding": "base64", "overwrite": true}); bad {
				t.Fatal(m)
			}
			if got, _ := os.ReadFile(p); !bytes.Equal(got, bin) {
				t.Fatalf("%d bytes written", len(got))
			}
			if st, _ := os.Stat(p); st.Mode().Perm() != 0o750 {
				t.Errorf("mode %v", st.Mode())
			}
			if got, bad := down(p); bad || len(got) != 2 || got[1] != b64 || !strings.HasSuffix(got[0], "base64:") {
				t.Errorf("binary download: %.80q", got)
			}
			os.WriteFile(p, append(bin, "123456"...), 0o644)
			if got, bad := down(p); !bad || !strings.Contains(got[0], "larger") {
				t.Errorf("too large: %.80q", got)
			}

			for _, bad := range []args{
				{"path": dir, "content": "x", "overwrite": true},
				{"path": dir + "/", "content": "x"},
				{"path": "", "content": "x"},
				{"path": dir + "/no/file", "content": "x"},
				{"path": dir + "/n", "content": "%", "encoding": "base64"},
				{"path": dir + "/n", "content": "x", "encoding": "rot13"},
			} {
				if m, isErr := up(bad); !isErr {
					t.Errorf("%v accepted: %s", bad, m)
				}
			}
			if got, bad := down(dir + "/none"); !bad || !strings.Contains(got[0], "No such file") {
				t.Errorf("missing file: %q", got)
			}
			if !sftp { // the SFTP test server does not start in HOME
				if m, bad := up(args{"path": "~/-x", "content": "home"}); bad {
					t.Error(m)
				} else if got, _ := os.ReadFile("-x"); string(got) != "home" {
					t.Errorf("relative path: %q", got)
				}
				os.Remove("-x")
			}
			if left, _ := filepath.Glob(filepath.Join(dir, ".*part")); len(left) > 0 {
				t.Errorf("left behind: %v", left)
			}
			e.mu.Lock()
			defer e.mu.Unlock()
			if len(e.acts) < 2 || e.acts[0] != "web: An MCP agent uploaded "+p || e.acts[1] != "web: An MCP agent downloaded "+p {
				t.Errorf("activity %q", e.acts)
			}
		})
	}
}

func TestOnlyThePathAnswers(t *testing.T) {
	e := start(t, true)
	base := strings.TrimSuffix(e.srv.URL(), e.srv.Settings().Path)
	secret := e.srv.Settings().Path
	const ping = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	post := func(url string, h map[string]string) int {
		t.Helper()
		req, _ := http.NewRequest("POST", url, strings.NewReader(ping))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		for k, v := range h {
			req.Header.Set(k, v)
		}
		c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		r, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if c := post(base+secret, nil); c != 200 {
		t.Fatalf("the path itself: %d", c)
	}
	for _, p := range []string{"", "/", "/mcp", "/sse", secret + "/", secret + "/x", "/" + secret, secret[:len(secret)-1],
		"/." + secret, "/x/.." + secret, strings.ToUpper(secret) + "X", "/%" + fmt.Sprintf("%x", secret[1]) + secret[2:]} {
		if c := post(base+p, nil); c != 404 {
			t.Errorf("%q: %d", p, c)
		}
	}
	if c := post(base+secret, map[string]string{"Origin": "https://evil.example"}); c != 404 {
		t.Errorf("cross-origin: %d", c)
	}
	if c := post(base+secret, map[string]string{"Sec-Fetch-Site": "cross-site"}); c != 404 {
		t.Errorf("cross-site: %d", c)
	}
}

// The port is free as soon as Close returns, even right after Start.
func TestRestartOnSamePort(t *testing.T) {
	s := config.MCPSettings{Enabled: true, Port: freePort(t), Path: config.NewMCPPath()}
	for i := range 200 {
		srv, err := Start(s, &conn.Registry{}, nil)
		if err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		srv.Close()
	}
}

func TestListen(t *testing.T) {
	e := start(t, true)
	s := e.srv.Settings()
	port := strconv.Itoa(s.Port)
	if _, err := Start(s, e.reg, nil); err == nil {
		t.Error("port in use not reported")
	}
	if ip := lanAddr(); ip != "" {
		if c, err := net.DialTimeout("tcp", net.JoinHostPort(ip, port), time.Second); err == nil {
			c.Close()
			t.Error("reachable from the network by default")
		}
	}
	e.srv.Close()
	s.AllInterfaces = true
	srv, err := Start(s, e.reg, nil) // the port is free again
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if ip := lanAddr(); ip != "" {
		if !strings.Contains(srv.URL(), ip) {
			t.Errorf("URL %s", srv.URL())
		}
		cl := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		cs, err := cl.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: srv.URL()}, nil)
		if err != nil {
			t.Fatalf("over the network: %v", err)
		}
		cs.Close()
	}
	s.Port, s.Path = freePort(t), ""
	if x, err := Start(s, e.reg, nil); err == nil {
		x.Close()
		t.Error("started without a path")
	}
}
