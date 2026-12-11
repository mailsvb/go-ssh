[← Back to README](../README.md)

# config.yaml

Saved connections live in a single, hand-editable `config.yaml`.

## Where it lives

Lookup order:

1. `config.yaml` next to the executable, if it exists (portable mode; for the
   `.app` bundle that is `go-ssh.app/Contents/MacOS/`)
2. otherwise the user config dir:
   - macOS: `~/Library/Application Support/go-ssh/config.yaml`
   - Windows: `%AppData%\go-ssh\config.yaml`
   - iOS and Android: inside the app's own storage

The file is created on the first stored connection with permissions `0600`.

## Format

```yaml
connections:
  - host: server.example.com
    port: 22
    user: alice
    password: secret          # stored in plain text
    host_key:                 # pinned on first accepted connect
      type: ssh-ed25519
      fingerprint: SHA256:…
      key: ssh-ed25519 AAAAC3Nz…
```

A connection made with a key stores the key itself instead of a password (a
PuTTY key is converted to OpenSSH form, still encrypted if it was):

```yaml
  - host: server.example.com
    port: 22
    user: alice
    private_key: |
      -----BEGIN OPENSSH PRIVATE KEY-----
      b3BlbnNzaC1rZXktdjEAAAAACmFlczI1Ni1jdHIAAAAGYmNyeXB0AAAAGAAAABA…
      -----END OPENSSH PRIVATE KEY-----
    key_passphrase: secret    # only for encrypted keys; plain text
```

After [Setup SSH login](ssh-keys.md#setup-ssh-login), an entry holds both:
`private_key` for the generated key and the old `password`, kept for backward
compatibility. Such an entry logs in with the key and only falls back to the
password if the server refuses the key.

Entries are identified by `user` + `host` + `port`. Remove `host_key` to
re-verify a server.

The `sync:` block holds the settings for [syncing connections](sync.md).

> [!WARNING]
> Passwords, keys and key passphrases are stored in plain text. Keep the file private.
