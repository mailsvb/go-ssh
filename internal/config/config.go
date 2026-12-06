// Package config loads and saves the single config.yaml file that holds
// every stored SSH connection.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

// FileName is the name of the configuration file.
const FileName = "config.yaml"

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
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	User     string `yaml:"user"`
	Password string `yaml:"password,omitempty"`
	// PrivateKey is a private key in OpenSSH text form, used instead of the
	// password when set. KeyPassphrase unlocks it if it is encrypted.
	PrivateKey    string   `yaml:"private_key,omitempty"`
	KeyPassphrase string   `yaml:"key_passphrase,omitempty"`
	HostKey       *HostKey `yaml:"host_key,omitempty"`
}

// Label renders the connection as "user@host:port".
func (c Connection) Label() string {
	return fmt.Sprintf("%s@%s", c.User, Address(c.Host, c.Port))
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
	if c.Host != o.Host || c.Port != o.Port || c.User != o.User ||
		c.Password != o.Password || c.PrivateKey != o.PrivateKey ||
		c.KeyPassphrase != o.KeyPassphrase {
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

// SyncSettings say where the connections are synced to. They stay on this
// device: only the connections are synced.
type SyncSettings struct {
	// URL is the remote file, e.g. https://fs.example/go-ssh/config.sync.
	URL string `yaml:"url"`
	// Token is the bearer token the server accepts for URL.
	Token string `yaml:"token,omitempty"`
	// Passphrase encrypts the remote file; every device uses the same one.
	Passphrase string `yaml:"passphrase,omitempty"`
	// CertSHA256, if set, pins the server's TLS certificate by the SHA-256
	// of its DER form (hex), for a server with a self-signed certificate.
	CertSHA256 string `yaml:"cert_sha256,omitempty"`
}

// Enabled reports whether s is complete enough to sync with.
func (s *SyncSettings) Enabled() bool {
	return s != nil && s.URL != "" && s.Passphrase != ""
}

// Config is the content of config.yaml.
type Config struct {
	Connections []Connection  `yaml:"connections"`
	Sync        *SyncSettings `yaml:"sync,omitempty"`
}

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

// Store couples a Config with the file it was read from.
type Store struct {
	Path string
}

// ResolvePath returns the config file to use: config.yaml next to the
// executable if it exists, otherwise <UserConfigDir>/go-ssh/config.yaml.
func ResolvePath() (string, error) {
	exe, err := os.Executable()
	if err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
	}
	userDir, uerr := os.UserConfigDir()
	return resolve(exe, userDir, err, uerr)
}

func resolve(exe, userDir string, exeErr, userErr error) (string, error) {
	if exeErr == nil {
		p := filepath.Join(filepath.Dir(exe), FileName)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p, nil
		}
	}
	if userErr != nil {
		return "", fmt.Errorf("locate user config dir: %w", userErr)
	}
	return filepath.Join(userDir, AppDir, FileName), nil
}

// Load reads the config. A missing file yields an empty config.
func (s Store) Load() (*Config, error) {
	data, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return &Config{}, nil
	}
	if err != nil {
		return nil, err
	}
	var c Config
	if err := yaml.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", s.Path, err)
	}
	DefaultPorts(c.Connections)
	return &c, nil
}

// DefaultPorts sets port 22 on the connections that have none.
func DefaultPorts(list []Connection) {
	for i := range list {
		if list[i].Port == 0 {
			list[i].Port = 22
		}
	}
}

// Save writes the config atomically with 0600 permissions.
func (s Store) Save(c *Config) error {
	data, err := Marshal(c)
	if err != nil {
		return err
	}
	return WriteFileAtomic(s.Path, data)
}

// Marshal encodes v as YAML the way config.yaml is written.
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
