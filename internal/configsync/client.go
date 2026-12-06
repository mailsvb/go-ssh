package configsync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go-ssh/internal/config"
)

// maxRemote caps what is read from the server: a sync file of thousands of
// connections stays far below it.
const maxRemote = 8 << 20

var (
	// ErrConflict means the remote file changed since it was read.
	ErrConflict = errors.New("the synced file changed meanwhile")
	// ErrAuth means the server refused the token.
	ErrAuth = errors.New("the server refused the sync token")
	// ErrNoETag means the server does not version its files, so it cannot be
	// written safely; go-fs needs ETag support for this.
	ErrNoETag = errors.New("the server sends no ETag, so it cannot sync safely (go-fs too old?)")
)

// client reads and writes the remote file over HTTP.
type client struct {
	url   string
	token string
	http  *http.Client
}

func newClient(s config.SyncSettings) (*client, error) {
	u, err := url.Parse(strings.TrimSpace(s.URL))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("the sync URL %q is not an http(s) URL", s.URL)
	}
	if u.Scheme == "http" && !loopback(u.Hostname()) {
		return nil, errors.New("the sync URL must use https (http is only allowed for localhost)")
	}
	if strings.HasSuffix(u.Path, "/") || u.Path == "" {
		return nil, errors.New("the sync URL must name a file, not a folder")
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if s.CertSHA256 != "" {
		pin, err := parsePin(s.CertSHA256)
		if err != nil {
			return nil, err
		}
		tr.TLSClientConfig = &tls.Config{
			// The certificate is checked by its fingerprint below instead of
			// a chain, as a self-signed one has none.
			InsecureSkipVerify: true,
			VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
				if len(raw) == 0 {
					return errors.New("the server sent no certificate")
				}
				got := sha256.Sum256(raw[0])
				if !bytes.Equal(got[:], pin) {
					return fmt.Errorf("the server certificate is %s, not the pinned one", hex.EncodeToString(got[:]))
				}
				return nil
			},
		}
	}
	return &client{
		url:   u.String(),
		token: strings.TrimSpace(s.Token),
		http:  &http.Client{Transport: tr, Timeout: 60 * time.Second},
	}, nil
}

// parsePin reads a SHA-256 fingerprint as hex, with or without colons.
func parsePin(s string) ([]byte, error) {
	s = strings.ToLower(strings.NewReplacer(":", "", " ", "").Replace(s))
	s = strings.TrimPrefix(s, "sha256")
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != sha256.Size {
		return nil, errors.New("the certificate fingerprint must be 64 hex digits (SHA-256)")
	}
	return b, nil
}

func loopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (c *client) request(ctx context.Context, method string, body []byte) (*http.Request, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url, r)
	if err != nil {
		return nil, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	// Never served from or stored in a cache on the way.
	req.Header.Set("Cache-Control", "no-cache")
	return req, nil
}

// get reads the remote file. data is nil when there is none yet.
func (c *client) get(ctx context.Context) (data []byte, etag string, err error) {
	req, err := c.request(ctx, http.MethodGet, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, "", nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, "", ErrAuth
	default:
		return nil, "", fmt.Errorf("reading the synced file: server answered %s", resp.Status)
	}
	etag = resp.Header.Get("ETag")
	if etag == "" {
		return nil, "", ErrNoETag
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, maxRemote+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > maxRemote {
		return nil, "", errors.New("the synced file is too large")
	}
	return data, etag, nil
}

// put writes the remote file if it is still the version etag names, or, for
// an empty etag, if there is none. It returns the new ETag.
func (c *client) put(ctx context.Context, data []byte, etag string) (string, error) {
	req, err := c.request(ctx, http.MethodPut, data)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	if etag != "" {
		req.Header.Set("If-Match", etag)
	} else {
		req.Header.Set("If-None-Match", "*")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
	case http.StatusPreconditionFailed:
		return "", ErrConflict
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", ErrAuth
	case http.StatusNotFound:
		// go-fs answers a write it does not allow with 404
		return "", errors.New("the server refused to write the synced file: the token needs create and overwrite rights for it")
	default:
		return "", fmt.Errorf("writing the synced file: server answered %s", resp.Status)
	}
	tag := resp.Header.Get("ETag")
	if tag == "" {
		return "", ErrNoETag
	}
	return tag, nil
}

// Check reports what is wrong with the settings' URL or certificate pin,
// without contacting the server.
func Check(s config.SyncSettings) error {
	_, err := newClient(s)
	return err
}
