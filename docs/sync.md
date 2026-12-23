[← Back to README](../README.md)

# Syncing connections

The stored connections can be kept in step across devices through a file on
a [go-fs](https://github.com/mailsvb/go-fs) server. The file is encrypted on
the device with your [app password](configuration.md#the-app-password)
(scrypt and XChaCha20-Poly1305), so the server only ever holds ciphertext.
Every device must use the same URL, token and app password.

## Setup

1. On go-fs, enable HTTPS and create a token in the admin interface (TOKENS
   tab) that may reach `^/go-ssh/` and may create and overwrite files. go-fs
   must send `ETag` and honour `If-Match` on plain HTTP PUTs; an older go-fs
   is refused.
2. In go-ssh, open the gear on the connect screen and choose **Sync**. Enter the
   file URL (for example `https://fs.example/go-ssh/config.sync`) and the
   token. For a self-signed certificate, enter its SHA-256 fingerprint as
   well; the certificate is then checked by that fingerprint alone. Plain
   `http` is only accepted for `localhost`.

There is no separate sync passphrase: the app password encrypts the synced
file.

## How it merges

go-ssh syncs at startup and after every saved or deleted connection.
**Sync now** pulls changes made on other devices. Changes are merged per
connection and per field. For example, a host key pinned on one device and a
password changed on another both survive. If two devices changed the same
field, this device's value is kept and the status line in the **Sync**
settings says so. A connection
deleted on one device is deleted everywhere, unless another device changed it
meanwhile. Writes use `If-Match`, so two devices saving at once never
overwrite each other: the later one merges again and retries.

## Changing the password

**Change password** on one device encrypts its config file with the new
password and keeps the old one, encrypted, until the next sync. That sync
opens the synced file with the old password and writes it again with the new
one.

The other devices then can't open the synced file, and nothing is uploaded.
They show an error that leads to the **Sync** settings, where **Enter
password** takes the new password.
go-ssh checks that it opens the synced file and then makes it that device's
app password too.

## Upgrading devices

Older versions had a separate sync passphrase. When a device moves to the
encrypted config (see [configuration](configuration.md#upgrading-from-a-plaintext-configyaml)):

- If you choose the old sync passphrase as the app password, nothing changes
  on the server.
- If you choose another password, the next sync encrypts the synced file
  with it. Devices still on an older version then fail with "wrong
  passphrase" and upload nothing until they are updated.
- Use the same new password on every device. A device that upgrades with the
  same password opens the file right away. A device that upgrades with a
  different password encrypts the file with its own password, and the other
  devices are asked for it.

### Aliases

Aliases of connections are synced too. A version without aliases drops them
from the synced file when it uploads a change, and they then disappear on the
other devices as well. Update every device before you use them.

### View

Whether the connect screen shows [cards or a list](usage.md#connect-screen) is
synced as well: switch it on one device and the others follow at their next
sync. If both changed it, the device that syncs last wins. A version without
this setting drops it from the synced file when it uploads a change; the next
device that switches the view puts it back. Phones and tablets always show the
list, but keep the setting for the others.

### Serial devices

Connections to [serial devices](usage.md#serial-devices) are synced and merged
like the others. A version without them drops them from the synced file when it
uploads a change; the next device that knows them puts them back. Phones and
tablets do not show them, but keep them for the others.

### Operating systems

The [operating system](usage.md#operating-system-icons) found for a connection
is synced, so its icon shows on every device. It never causes a conflict: each
device keeps what it found itself until its next connect. Finding it does not
count as a change either, so a connection you deleted on another device stays
deleted. If a version without this field drops it, the devices that know it put
it back.

## Settings

The settings are stored in the [encrypted config](configuration.md) and are
never uploaded:

```yaml
sync:
  url: https://fs.example/go-ssh/config.sync
  token: …                    # go-fs bearer token
  cert_sha256: …              # optional, for a self-signed certificate
  legacy_passphrases: […]     # earlier passwords, until the next sync
```

Next to the config file, `sync-state.enc` holds the connections as last
synced, encrypted with the app password. The next merge uses it to tell
changes from deletions. To start a new synced file, point every device at a
new file URL.
