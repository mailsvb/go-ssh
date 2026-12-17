package ui

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"go-ssh/internal/config"
	"go-ssh/internal/keylogin"
	"go-ssh/internal/sshclient"
	"go-ssh/internal/sshkey"
)

// keyState is how far key login is for a session that logged in with its
// password.
type keyState int

const (
	keyUnknown     keyState = iota // not checked: the session logged in with a key
	keyChecking                    // the background check runs
	keySupported                   // the server could take key logins
	keyUnsupported                 // it cannot, or the check failed
	keySettingUp                   // "Setup SSH login" runs
	keyDone                        // a key was set up during this session
)

const (
	keyCheckTimeout = 20 * time.Second
	keySetupTimeout = 60 * time.Second
)

// loginInfo is what a session logged in with.
type loginInfo struct {
	host     string
	port     int
	user     string
	password string
	signer   ssh.Signer // the private key, nil for password logins
	hostKey  config.HostKey
	// crypto are the algorithm settings the session was opened with.
	crypto *config.CryptoSettings
}

// startKeyCheck finds out in the background whether key login could work:
// the server must offer it, and the user's authorized_keys must be
// writable.
func (tv *terminalView) startKeyCheck() {
	cn := tv.cn
	if !cn.OffersPublicKey() {
		tv.keyLogin = keyUnsupported
		return
	}
	tv.keyLogin = keyChecking
	go func() {
		ctx, cancel := context.WithTimeout(tv.ctx, keyCheckTimeout)
		defer cancel()
		err := keylogin.Probe(ctx, cn)
		tv.app.post(func() {
			if tv.keyLogin != keyChecking || tv.cn != cn {
				return
			}
			if err != nil {
				tv.keyLogin = keyUnsupported
				return
			}
			tv.keyLogin = keySupported
		})
	}()
}

// setupKeyLogin creates a key pair for tv's connection, adds the public key
// to the server's authorized_keys, checks that it logs in, and stores the
// private key in the config file next to the password.
func (a *App) setupKeyLogin(tv *terminalView) {
	if tv.keyLogin != keySupported {
		return
	}
	tv.keyLogin = keySettingUp
	l, cn := tv.login, tv.cn
	hk := cn.Info().HostKey
	comment := keyComment(time.Now())
	go func() {
		ctx, cancel := context.WithTimeout(tv.ctx, keySetupTimeout)
		defer cancel()
		privateKey, line, err := installKey(ctx, cn, l, hk, comment)
		a.post(func() {
			if tv.ctx.Err() != nil {
				return // the session was closed meanwhile
			}
			if err != nil {
				tv.keyLogin = keySupported
				a.tabs.notify("SSH login setup for "+tv.label+" failed: "+err.Error(), true)
				return
			}
			a.cfg.Edit(l.user, l.host, l.port, func(e *config.Connection) {
				e.PrivateKey = string(privateKey)
				e.KeyPassphrase = ""
				if e.Password == "" {
					e.Password = l.password
				}
				e.HostKey = &hk
			})
			if err := a.saveConfig(); err != nil {
				// Without the private key stored, the key on the server is
				// of no use: take it away again.
				tv.keyLogin = keySupported
				a.tabs.notify("SSH login setup failed: cannot save the config file: "+err.Error(), true)
				go func() {
					ctx, cancel := context.WithTimeout(tv.ctx, keyCheckTimeout)
					defer cancel()
					keylogin.Remove(ctx, cn, line)
				}()
				return
			}
			tv.keyLogin = keyDone
			a.tabs.notify("SSH key login set up for "+tv.label+".", false)
		})
	}()
}

// installKey generates the key pair, installs the public key with c and
// tries a key login on a new connection. If that fails, the key is removed
// again. It returns the private key in OpenSSH form and the authorized_keys
// line.
func installKey(ctx context.Context, c keylogin.Execer, l loginInfo, hk config.HostKey, comment string) ([]byte, string, error) {
	signer, privateKey, line, err := sshkey.Generate(comment)
	if err != nil {
		return nil, "", fmt.Errorf("cannot create a key: %w", err)
	}
	if err := keylogin.Install(ctx, c, line); err != nil {
		return nil, "", fmt.Errorf("cannot add the key on the server: %w", err)
	}
	p := sshclient.Params{Host: l.host, Port: l.port, User: l.user, Signer: signer, Pinned: &hk, Crypto: l.crypto}
	test, err := sshclient.Dial(ctx, p, func(sshclient.HostKeyRequest) bool { return false })
	if err != nil {
		keylogin.Remove(ctx, c, line)
		return nil, "", fmt.Errorf("the server did not accept the new key, so it was removed again (%v)", err)
	}
	test.Close()
	return privateKey, line, nil
}

// keyComment names a generated key in authorized_keys, so it can be told
// apart there: "go-ssh@<this computer> <date>".
func keyComment(now time.Time) string {
	c := "go-ssh"
	if h, err := os.Hostname(); err == nil {
		if h = strings.Join(strings.Fields(h), ""); h != "" {
			c += "@" + h
		}
	}
	return c + " " + now.Format("2006-01-02")
}
