[← Back to README](../README.md)

# SSH keys

## Logging in with a key

The password field also takes a private key:

- **Paste** the key text. Pasted keys must be OpenSSH-style text: the
  `-----BEGIN OPENSSH PRIVATE KEY-----` format, or the PEM forms ssh-keygen
  also reads (`BEGIN RSA PRIVATE KEY`, `BEGIN EC PRIVATE KEY`,
  `BEGIN PRIVATE KEY`). For a PuTTY key, open the file instead.
- **Pick a file** with the key button at the right end of the field. It opens
  in `~/.ssh` and takes OpenSSH/PEM key files and PuTTY `.ppk` files
  (format 2 and 3).

The field then shows the key (name, type, comment) instead of the password;
its **×** goes back to password login. An encrypted key adds a **Key
passphrase** field.

Key login is always preferred. If the stored connection has a key and you
type its password, go-ssh tries the stored key first; if it uses a key and a
password is stored as well, the password is the fallback when the server
refuses the key (the tab bar says so). A key with no stored password does
not fall back.

## Supported keys

Supported key types: Ed25519, RSA, ECDSA (P-256/384/521).

Not supported: DSA and FIDO/security keys, SSH agents, PuTTY keys protected
with Argon2d (re-save them with Argon2id in PuTTYgen), and PEM EC keys with
explicit curve parameters (convert them with `ssh-keygen -p -f <file>`).

## Setup SSH login

After a password login, go-ssh checks in the background whether key login
could work: the server must offer `publickey` login, and `~/.ssh/authorized_keys`
must be creatable or writable (checked with `/bin/sh` in a hidden session).
If so, the [tab menu](usage.md#tabs) offers **Setup SSH login**, which

1. creates a new Ed25519 key pair for this connection,
2. appends the public key to `~/.ssh/authorized_keys` on the server (the
   directory and file are created `700`/`600` if missing, group and other
   write access is removed, like `ssh-copy-id`); its comment is
   `go-ssh@<this computer> <date>`,
3. logs in once with the new key on a separate connection to make sure it
   works, and removes the key from the server again if it does not,
4. stores the private key (without a key passphrase) as `private_key` in
   the [encrypted config](configuration.md), next to the kept `password`. The entry is
   created if the connection was not stored.

The next connect uses the key. Servers whose `AuthorizedKeysFile` points
elsewhere fail step 3 and are left unchanged.
