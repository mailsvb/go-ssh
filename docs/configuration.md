[← Back to README](../README.md)

# Configuration

Saved connections and the sync settings live in a single file, `config.enc`.
It is encrypted with an **app password** that you enter at every start.

## The app password

- **First start:** go-ssh asks you to choose a password (at least 8
  characters, entered twice). It then creates an empty `config.enc`.
- **Every start:** go-ssh asks for the password before the connect screen
  shows. The key is derived once (scrypt), so this takes a moment.
- **Change password** (gear, then **Security**) asks for the current
  password and a new one. It then encrypts the config file again. If
  [sync](sync.md) is on, the next sync encrypts the synced file with the new
  password too.
- **Forgot the password?** The unlock screen offers **Start over**. It
  renames the file to `config.enc.old` (and `sync-state.enc` to
  `sync-state.enc.old`) and asks for a new password. The stored connections
  are lost on this device unless sync brings them back: set sync up again,
  using the same password as the other devices. The `.old` file can still be
  opened if the password comes back to you.

The password cannot be recovered. It never leaves the device and is never
stored. The same password encrypts the [synced file](sync.md), so every
device that syncs must use the same one.

## Where it lives

Lookup order:

1. `config.enc` (or a `config.yaml` of an older version) next to the
   executable, if it exists. This is portable mode; for the `.app` bundle the
   folder is `go-ssh.app/Contents/MacOS/`.
2. Otherwise the user config dir:
   - macOS: `~/Library/Application Support/go-ssh/config.enc`
   - Windows: `%AppData%\go-ssh\config.enc`
   - iOS and Android: inside the app's own storage

The file has permissions `0600`. It is encrypted with scrypt
(N=2¹⁵, r=8, p=1) and XChaCha20-Poly1305, and its header is authenticated
too.

## Upgrading from a plaintext config.yaml

Older versions stored `config.yaml` (and `sync-state.yaml`) in plain text. If
go-ssh finds only a `config.yaml`, it opens **Protect your connections** and
asks for a new password. Then go-ssh:

1. reads `config.yaml`,
2. writes `config.enc` and reads it back to make sure it opens,
3. encrypts `sync-state.yaml` the same way, as `sync-state.enc`,
4. removes `config.yaml` and `sync-state.yaml`.

If go-ssh is interrupted halfway, the next start finds `config.enc`, asks
for the password and finishes the cleanup. A `config.enc` always wins over
a leftover `config.yaml`.

If sync was set up, the old sync passphrase is no longer needed. If it
differs from the new password, it is kept inside the encrypted file until
the next successful sync. That sync opens the synced file with the old
passphrase and writes it again with the new password. See
[sync](sync.md#upgrading-devices) for what this means for your other devices.

> [!NOTE]
> The plaintext files are deleted, not overwritten. Copies may remain in
> backups (Time Machine, cloud backups) or on the disk itself.

## Content

The file is no longer hand-editable. Decrypted, it holds the same YAML as
before:

```yaml
connections:
  - alias: web                # optional, the name in the list
    host: server.example.com
    port: 22
    user: alice
    password: secret
    host_key:                 # pinned on first accepted connect
      type: ssh-ed25519
      fingerprint: SHA256:…
      key: ssh-ed25519 AAAAC3Nz…
    os: debian                # found on every connect, for the icon
```

A connection made with a key stores the key itself instead of a password. A
PuTTY key is converted to OpenSSH form, and stays encrypted if it was:

```yaml
  - host: server.example.com
    port: 22
    user: alice
    private_key: |
      -----BEGIN OPENSSH PRIVATE KEY-----
      …
      -----END OPENSSH PRIVATE KEY-----
    key_passphrase: secret    # only for encrypted keys
```

After [Setup SSH login](ssh-keys.md#setup-ssh-login), an entry holds both:
`private_key` for the generated key and the old `password`, kept for backward
compatibility. Such an entry logs in with the key and only falls back to the
password if the server refuses the key.

Entries are identified by `user` + `host` + `port`. To delete one, press the
bin on its card (or **Delete** in its editor) and confirm. With sync on, the
deletion reaches the other devices too.

Connections to [serial devices](usage.md#serial-devices) have a list of their
own, with one entry for each device:

```yaml
serial:
  - alias: router             # optional, the name in the list
    device: usb:0403:6001:A50285BI   # USB vendor, product and serial number
    product: FT232R USB UART  # what the device calls itself
    baud: 115200
    data_bits: 8
    parity: N                 # N, E or O
    stop_bits: 1
```

`view: list` or `view: cards` is how the [connect screen](usage.md#connect-screen)
shows the connections; it is synced.

The `sync:` block holds the settings for [syncing connections](sync.md), the
`mcp:` block those of the [MCP server](mcp.md#settings-in-the-config-file).

## Encryption algorithms

The gear in the top right corner of the connect screen opens the settings.
**Security** sets the algorithms go-ssh offers to servers, with one dropdown for
each group: key exchange, ciphers, MACs and host keys. Each field shows the
allowed algorithms and how many of the group they are; click it to open a
list of checkboxes and tick the ones to allow. go-ssh prefers them in the
order listed and the server picks the first one it also supports.

- **Modern only** allows the hybrid post-quantum `mlkem768x25519-sha256`
  and `curve25519-sha256` key exchanges, the AEAD ciphers
  (`chacha20-poly1305@openssh.com`, AES-GCM), encrypt-then-MAC MACs, and
  Ed25519, ECDSA and RSA SHA-2 host keys (plus ML-DSA in builds that have it).
- **Defaults** goes back to what the SSH library offers on its own, which
  also includes a few older algorithms for compatibility.
- Algorithms with known weaknesses (`ssh-rsa` SHA-1 signatures,
  `diffie-hellman-group1-sha1`, CBC ciphers, RC4 and others) are always in
  the lists, marked *legacy, insecure*, and a field with one allowed shows
  *legacy*. Allow one only for an old server or network device that has
  nothing better.

Each group needs at least one algorithm. MACs are only used with ciphers
that are not AEAD.

If a server supports none of the allowed algorithms of a group, the
connection fails and an error says which group, what the server
offers, and whether go-ssh could use one of those once you allow it. An
**Security settings** button in the message opens the section.

A saved host key keeps working: go-ssh prefers the pinned key's type, so a
server with several host keys keeps showing the same one. If the settings no
longer allow the pinned key's type, go-ssh refuses to connect and says so.
Allow the type again, or delete the saved connection to accept a new key.

The settings stay on this device and are not synced. They are kept in the
encrypted config file. There is no `crypto:` block while the defaults are
in use:

```yaml
crypto:
  key_exchanges: [mlkem768x25519-sha256, curve25519-sha256]
  ciphers: [chacha20-poly1305@openssh.com, aes256-gcm@openssh.com, aes128-gcm@openssh.com]
  macs: [hmac-sha2-512-etm@openssh.com, hmac-sha2-256-etm@openssh.com]
  host_keys: [ssh-ed25519, ecdsa-sha2-nistp256, ecdsa-sha2-nistp384, ecdsa-sha2-nistp521, rsa-sha2-512, rsa-sha2-256]
```
