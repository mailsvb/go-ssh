// Package config loads and saves the single config file that holds every
// stored SSH connection. The file is encrypted with the app password; a
// plaintext config.yaml of an older version is read once to migrate it.
package config

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

// FileName is the name of the encrypted configuration file.
const FileName = "config.enc"

// LegacyFileName is the plaintext configuration file of older versions,
// read only to migrate it.
const LegacyFileName = "config.yaml"

// AppDir is the directory name used below the OS user config dir.
const AppDir = "go-ssh"

// HostKey is a pinned SSH host key.
type HostKey struct {
	Type        string `yaml:"type"`
	Fingerprint string `yaml:"fingerprint"`
	// Key is the public key in authorized_keys form ("ssh-ed25519 AAAA…").
	Key string `yaml:"key"`
}

// Connection is one stored SSH connection.
type Connection struct {
	// Alias, if set, is the name the connection is listed by.
	Alias    string `yaml:"alias,omitempty"`
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	User     string `yaml:"user"`
	Password string `yaml:"password,omitempty"`
	// PrivateKey is a private key in OpenSSH text form, used instead of the
	// password when set. KeyPassphrase unlocks it if it is encrypted.
	PrivateKey    string   `yaml:"private_key,omitempty"`
	KeyPassphrase string   `yaml:"key_passphrase,omitempty"`
	HostKey       *HostKey `yaml:"host_key,omitempty"`
	// OS is the operating system vendor found at the last connect, one of
	// osinfo.Vendors; empty if it is not known.
	OS string `yaml:"os,omitempty"`
}

// Label renders the connection as "user@host:port".
func (c Connection) Label() string {
	return fmt.Sprintf("%s@%s", c.User, Address(c.Host, c.Port))
}

// Name is what the connection is listed by: its alias, or its label.
func (c Connection) Name() string {
	if c.Alias != "" {
		return c.Alias
	}
	return c.Label()
}

// Address joins host and port, bracketing IPv6 literals.
func Address(host string, port int) string {
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		return fmt.Sprintf("[%s]:%d", host, port)
	}
	return fmt.Sprintf("%s:%d", host, port)
}

// Same reports whether c and o identify the same endpoint and user.
func (c Connection) Same(o Connection) bool {
	return strings.EqualFold(c.Host, o.Host) && c.Port == o.Port && c.User == o.User
}

// Equal reports whether c and o hold the same values in every field.
func (c Connection) Equal(o Connection) bool {
	if c.Alias != o.Alias || c.Host != o.Host || c.Port != o.Port || c.User != o.User ||
		c.Password != o.Password || c.PrivateKey != o.PrivateKey ||
		c.KeyPassphrase != o.KeyPassphrase || c.OS != o.OS {
		return false
	}
	return SameHostKey(c.HostKey, o.HostKey)
}

// SameHostKey reports whether two pinned host keys, either of which may be
// nil, are the same.
func SameHostKey(a, b *HostKey) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// Clone returns a copy of c that shares no memory with it.
func (c Connection) Clone() Connection {
	if c.HostKey != nil {
		hk := *c.HostKey
		c.HostKey = &hk
	}
	return c
}

// CloneConnections deep-copies a list of connections.
func CloneConnections(list []Connection) []Connection {
	if list == nil {
		return nil
	}
	out := make([]Connection, len(list))
	for i, c := range list {
		out[i] = c.Clone()
	}
	return out
}

// SerialConnection is a stored connection to a serial device, such as a
// USB-to-serial converter.
type SerialConnection struct {
	// Alias, if set, is the name the connection is listed by.
	Alias string `yaml:"alias,omitempty"`
	// Device is the serial.Device.ID of the device. There is one connection
	// for each device.
	Device string `yaml:"device"`
	// Product is what the device calls itself, to name it while it is not
	// connected.
	Product string `yaml:"product,omitempty"`
	// The settings of the line; see serial.Settings.
	Baud     int    `yaml:"baud"`
	DataBits int    `yaml:"data_bits"`
	Parity   string `yaml:"parity"`
	StopBits int    `yaml:"stop_bits"`
}

// Name is what the connection is listed by.
func (c SerialConnection) Name() string {
	switch {
	case c.Alias != "":
		return c.Alias
	case c.Product != "":
		return c.Product
	}
	return c.Device
}

// SyncSettings say where the connections are synced to. They stay on this
// device: only the connections are synced.
type SyncSettings struct {
	// URL is the remote file, e.g. https://fs.example/go-ssh/config.sync.
	URL string `yaml:"url"`
	// Token is the bearer token the server accepts for URL.
	Token string `yaml:"token,omitempty"`
	// Passphrase is the separate sync passphrase of older versions. It is
	// only read from a legacy config.yaml; the app password encrypts the
	// remote file now.
	Passphrase string `yaml:"passphrase,omitempty"`
	// LegacyPassphrases are earlier passwords of the remote file, kept until
	// a sync has encrypted the file with the app password.
	LegacyPassphrases []string `yaml:"legacy_passphrases,omitempty"`
	// CertSHA256, if set, pins the server's TLS certificate by the SHA-256
	// of its DER form (hex), for a server with a self-signed certificate.
	CertSHA256 string `yaml:"cert_sha256,omitempty"`
}

// AddLegacy remembers p as an earlier password of the remote file.
func (s *SyncSettings) AddLegacy(p string) {
	if p != "" && !slices.Contains(s.LegacyPassphrases, p) {
		s.LegacyPassphrases = append(s.LegacyPassphrases, p)
	}
}

// DropLegacy forgets the earlier passwords in done, once the remote file
// opens with the app password.
func (s *SyncSettings) DropLegacy(done []string) {
	s.LegacyPassphrases = slices.DeleteFunc(s.LegacyPassphrases, func(p string) bool {
		return slices.Contains(done, p)
	})
	if len(s.LegacyPassphrases) == 0 {
		s.LegacyPassphrases = nil
	}
}

// Enabled reports whether s is complete enough to sync with.
func (s *SyncSettings) Enabled() bool {
	return s != nil && s.URL != ""
}

// CryptoSettings restrict the algorithms offered to SSH servers. An empty
// list cannot be saved by the UI; a nil *CryptoSettings means the defaults
// of golang.org/x/crypto/ssh. Like the sync settings they stay on this
// device: only the connections are synced.
type CryptoSettings struct {
	KeyExchanges []string `yaml:"key_exchanges,omitempty"`
	Ciphers      []string `yaml:"ciphers,omitempty"`
	MACs         []string `yaml:"macs,omitempty"`
	// HostKeys are host key algorithms; each one also allows its
	// certificate variant.
	HostKeys []string `yaml:"host_keys,omitempty"`
}

// Clone returns a deep copy of s; nil stays nil.
func (s *CryptoSettings) Clone() *CryptoSettings {
	if s == nil {
		return nil
	}
	return &CryptoSettings{
		KeyExchanges: slices.Clone(s.KeyExchanges),
		Ciphers:      slices.Clone(s.Ciphers),
		MACs:         slices.Clone(s.MACs),
		HostKeys:     slices.Clone(s.HostKeys),
	}
}

// DefaultMCPPort is the port the MCP server listens on unless another one is
// set. MCP has no port of its own; 8000 is what many MCP servers use.
const DefaultMCPPort = 8000

// MCPSettings configure the MCP server, which lets AI agents use the open
// connections. Like the sync settings they stay on this device; nil means
// the server is off.
type MCPSettings struct {
	Enabled bool `yaml:"enabled"`
	// AllInterfaces listens on every network interface instead of on this
	// computer only.
	AllInterfaces bool `yaml:"all_interfaces,omitempty"`
	// Port is the TCP port, 0 for DefaultMCPPort.
	Port int `yaml:"port,omitempty"`
	// Path is the random URL path the server answers on, with its leading
	// slash. Knowing it is what allows access.
	Path string `yaml:"path,omitempty"`
}

// ListenPort is the port to listen on.
func (s *MCPSettings) ListenPort() int {
	if s == nil || s.Port == 0 {
		return DefaultMCPPort
	}
	return s.Port
}

// Clone returns a copy of s; nil stays nil.
func (s *MCPSettings) Clone() *MCPSettings {
	if s == nil {
		return nil
	}
	c := *s
	return &c
}

// NewMCPPath returns a new random path for MCPSettings.
func NewMCPPath() string {
	b := make([]byte, 16)
	rand.Read(b) // never fails
	return "/" + hex.EncodeToString(b)
}

// Config is the content of the config file.
type Config struct {
	Connections []Connection `yaml:"connections"`
	// Serial are the stored connections to serial devices. They are synced.
	Serial []SerialConnection `yaml:"serial,omitempty"`
	Sync   *SyncSettings      `yaml:"sync,omitempty"`
	Crypto *CryptoSettings    `yaml:"crypto,omitempty"`
	MCP    *MCPSettings       `yaml:"mcp,omitempty"`
	// View is how the connect screen lists the connections, ViewCards or
	// ViewList; empty means it was never chosen (cards). It is synced.
	View string `yaml:"view,omitempty"`
}

// The values of Config.View.
const (
	ViewCards = "cards"
	ViewList  = "list"
)

// Find returns the stored connection matching user, host and port.
func (c *Config) Find(user, host string, port int) (Connection, bool) {
	key := Connection{User: user, Host: host, Port: port}
	for _, e := range c.Connections {
		if e.Same(key) {
			return e, true
		}
	}
	return Connection{}, false
}

// SerialIndex returns the index of the stored connection to the serial
// device, or -1.
func (c *Config) SerialIndex(device string) int {
	return slices.IndexFunc(c.Serial, func(e SerialConnection) bool { return e.Device == device })
}

// Upsert replaces the entry for the same user/host/port or appends a new one.
func (c *Config) Upsert(conn Connection) {
	for i, e := range c.Connections {
		if e.Same(conn) {
			c.Connections[i] = conn
			return
		}
	}
	c.Connections = append(c.Connections, conn)
}

// Delete removes the entry for user, host and port and reports whether
// there was one.
func (c *Config) Delete(user, host string, port int) bool {
	key := Connection{User: user, Host: host, Port: port}
	for i, e := range c.Connections {
		if e.Same(key) {
			c.Connections = append(c.Connections[:i:i], c.Connections[i+1:]...)
			return true
		}
	}
	return false
}

// Clone returns a deep copy of c.
func (c *Config) Clone() *Config {
	out := &Config{Connections: CloneConnections(c.Connections), Serial: slices.Clone(c.Serial), Crypto: c.Crypto.Clone(), MCP: c.MCP.Clone(), View: c.View}
	if c.Sync != nil {
		s := *c.Sync
		s.LegacyPassphrases = slices.Clone(s.LegacyPassphrases)
		out.Sync = &s
	}
	return out
}

// Edit lets f change the entry for user, host and port, appending a new
// entry if there is none. f only sets the fields it owns, so the others
// (a stored key next to a password, the pinned host key) are kept.
func (c *Config) Edit(user, host string, port int, f func(*Connection)) {
	key := Connection{User: user, Host: host, Port: port}
	for i := range c.Connections {
		if c.Connections[i].Same(key) {
			f(&c.Connections[i])
			return
		}
	}
	f(&key)
	c.Connections = append(c.Connections, key)
}

// DefaultPorts sets port 22 on the connections that have none.
func DefaultPorts(list []Connection) {
	for i := range list {
		if list[i].Port == 0 {
			list[i].Port = 22
		}
	}
}

// Marshal encodes v as YAML the way the config is written.
func Marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// WriteFileAtomic replaces path with data, readable by the owner only. The
// directory is created if needed, and the file is written next to path and
// renamed over it, so a reader never sees half of it.
func WriteFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))+"-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
