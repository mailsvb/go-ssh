[← Back to README](../README.md)

# Syncing connections

The stored connections can be kept in step across devices through a file on a
[go-fs](https://github.com/mailsvb/go-fs) server. The file is encrypted on the
device with a passphrase (scrypt and XChaCha20-Poly1305), so the server only
ever holds ciphertext. Every device must use the same URL, token and
passphrase.

## Setup

1. On go-fs, enable HTTPS and create a token in the admin interface (TOKENS
   tab) that may reach `^/go-ssh/` and may create and overwrite files. go-fs
   must send `ETag` and honour `If-Match` on plain HTTP PUTs; an older go-fs
   is refused.
2. In go-ssh, press **Set up** at the foot of the connect screen. Enter the
   file URL (for example `https://fs.example/go-ssh/config.sync`), the token
   and a passphrase. For a self-signed certificate, enter its SHA-256
   fingerprint as well; the certificate is then checked by that fingerprint
   alone. Plain `http` is only accepted for `localhost`.

## How it merges

go-ssh syncs at startup and after every saved connection. **Sync now** pulls
changes made on other devices. Changes are merged per connection and per field.
For example, a host key pinned on one device and a password changed on another
both survive. If two devices changed the same field, this device's value is kept
and the status line says so. A connection deleted on one device (by editing
`config.yaml`) is deleted everywhere, unless another device changed it
meanwhile. Writes use `If-Match`, so two devices saving at once never overwrite
each other: the later one merges again and retries.

## Settings

The settings are stored in [`config.yaml`](configuration.md) and are never
uploaded:

```yaml
sync:
  url: https://fs.example/go-ssh/config.sync
  token: …                    # go-fs bearer token; plain text
  passphrase: …               # encrypts the synced file; plain text
  cert_sha256: …              # optional, for a self-signed certificate
```

Next to `config.yaml`, `sync-state.yaml` holds the connections as last synced
(with their secrets, mode `0600`). The next merge uses it to tell changes from
deletions. A wrong passphrase stops the sync with an error, and nothing is
uploaded. To change the passphrase, point every device at a new file URL.
