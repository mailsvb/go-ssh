// Package mcpserver lets AI agents use the open SSH connections through the
// Model Context Protocol (MCP) over HTTP. It only passes requests on: the
// work is done by package conn, which owns the connections.
//
// The server answers on one secret path and with 404 everywhere else. Who
// knows the path may run commands on every open connection.
package mcpserver

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"go-ssh/internal/config"
	"go-ssh/internal/conn"
)

// maxBody bounds a request. It leaves room for a file of MaxFileSize with
// the overhead of base64 or JSON escapes.
const maxBody = 24 << 20

// Activity tells the user about something an agent did that the terminal
// does not show. name is the connection's name.
type Activity func(name, msg string, isErr bool)

// Server is a running MCP server.
type Server struct {
	ln       net.Listener
	http     *http.Server
	settings config.MCPSettings
}

// Start listens as s says and serves the connections in reg. An address
// that cannot be listened on is reported right away. activity may be nil; it
// is called from any goroutine.
func Start(s config.MCPSettings, reg *conn.Registry, activity Activity) (*Server, error) {
	host := "127.0.0.1"
	if s.AllInterfaces {
		host = ""
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(s.ListenPort())))
	if err != nil {
		return nil, err
	}
	srv, err := serve(ln, s, reg, activity)
	if err != nil {
		ln.Close()
	}
	return srv, err
}

// serve serves on ln, which could as well be a TLS listener.
func serve(ln net.Listener, s config.MCPSettings, reg *conn.Registry, activity Activity) (*Server, error) {
	// An empty path would leave the server open to everyone.
	if len(s.Path) < 2 || s.Path[0] != '/' {
		return nil, errors.New("no path set for the MCP server")
	}
	srv := &Server{ln: ln, settings: s, http: &http.Server{
		Handler:           handler(s.Path, reg, activity),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          log.New(io.Discard, "", 0),
	}}
	go srv.http.Serve(ln)
	return srv, nil
}

// handler serves MCP at path and 404 for anything else.
func handler(path string, reg *conn.Registry, activity Activity) http.Handler {
	if activity == nil {
		activity = func(string, string, bool) {}
	}
	t := &tools{reg: reg, activity: activity}
	server := t.server()
	// Stateless: an agent goes on as before after a restart of the app.
	h := http.Handler(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, MaxRequestBodyBytes: maxBody}))
	// Web pages have no business here, even if one learned the path.
	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(http.NotFound))
	h = cop.Handler(h)

	want := sha256.Sum256([]byte(path))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// EscapedPath: only the exact spelling counts.
		got := sha256.Sum256([]byte(r.URL.EscapedPath()))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			http.NotFound(w, r)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// Settings returns what the server was started with.
func (s *Server) Settings() config.MCPSettings { return s.settings }

// URL is the address for agents: on this computer, or with AllInterfaces on
// the network if it has an address there.
func (s *Server) URL() string {
	host := "127.0.0.1"
	if s.settings.AllInterfaces {
		if ip := lanAddr(); ip != "" {
			host = ip
		}
	}
	_, port, _ := net.SplitHostPort(s.ln.Addr().String())
	return "http://" + net.JoinHostPort(host, port) + s.settings.Path
}

// Close stops listening and ends all requests. Commands that run in a
// terminal go on there. The port is free when it returns.
func (s *Server) Close() error {
	err := s.http.Close()
	// http.Server only closes a listener that Serve has got to, which may
	// not be the case yet. Closing it twice does no harm.
	s.ln.Close()
	return err
}

// lanAddr returns an IPv4 address of this computer on a local network, or
// "".
func lanAddr() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
			return n.IP.String()
		}
	}
	return ""
}

// version is the app's version as far as the build knows it.
func version() string {
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return strings.Trim(bi.Main.Version, "()")
	}
	return "devel"
}
