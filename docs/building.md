[← Back to README](../README.md)

# Building go-ssh

Targets: macOS arm64 and Windows x86_64, plus iOS and Android (untested on
devices yet, see [Phones and tablets](usage.md#phones-and-tablets)).

```bash
make mac       # dist/go-ssh-darwin-arm64
make mac-app   # dist/go-ssh.app (bundle around the arm64 binary)
make mac-release MAC_IDENTITY="go-ssh Self-Signed"  # signed app + dist/go-ssh-<VERSION>-macos-arm64.dmg
make windows   # dist/go-ssh-windows-amd64.exe (cross-compiles from macOS)
make windows-release VERSION=0.2.0  # dist/go-ssh-<VERSION>-windows-amd64.exe with the version in its properties
make ios-sim   # dist/ios-sim/go-ssh.app for the iOS Simulator (Apple Silicon)
make ios       # dist/ios/go-ssh.app + dist/go-ssh.ipa, signed for an iPhone
make ios-install DEVICE="<iPhone>"  # install and start it (see Sideloading)
make android   # dist/go-ssh.apk (needs ANDROID_HOME with an NDK)
make icons     # regenerate the app icons from assets/*.svg
make test
make run
```

Requires Go 1.27+. The macOS build needs Xcode command line tools (cgo).

## App icon

The logo lives in `assets/logo.svg` (desktop, rounded tile) and
`assets/logo-mobile.svg` (full-bleed; iOS and Android round the corners
themselves). `make icons` renders everything the builds use from them and
needs `rsvg-convert` (`brew install librsvg`) and macOS `iconutil`:

- `assets/appicon.png`, `assets/appicon-mobile.png`: 1024 px renders; gogio
  takes the mobile one for `make android`
- `packaging/macos/AppIcon.icns`: the icon of `go-ssh.app`
- `packaging/ios/Assets.xcassets`: the asset catalog for `make ios` and
  `make ios-sim`
- `rsrc_windows_amd64.syso`, `rsrc_windows_arm64.syso`: Windows icon and
  version resources, linked by `go build` on its own

The generated files are committed, so the builds themselves need none of
these tools. The bare `dist/go-ssh-darwin-arm64` binary carries no icon:
a plain macOS executable has no place for one, so use `make mac-app`.

## Releasing

Releases are built on GitHub by the **Release** workflow
(`.github/workflows/release.yml`), for macOS and Windows in one run:

- macOS: tests, builds `go-ssh.app` for Apple Silicon, signs app and disk
  image with a self-signed certificate:
  `go-ssh-<version>-macos-arm64.dmg`
- Windows: vets the Windows code and cross-compiles the x86_64 .exe, with
  the version in its file properties: `go-ssh-<version>-windows-amd64.exe`
  (not code-signed, see the README)

Both run in parallel. Only when both have passed does a last job publish
the two files, each with its SHA-256, as release `v<version>`. The tag is
created by the release; nothing is committed.

### macOS signing

A self-signed certificate doesn't get past Gatekeeper (users approve the app
once, see the README), but it gives every release the same identity, so
macOS keeps the app's permissions across updates. Use the same certificate
for every release.

#### The certificate (once)

Either in Keychain Access › Certificate Assistant › Create a Certificate:
name `go-ssh Self-Signed`, Identity Type *Self-Signed Root*, Certificate
Type *Code Signing*, tick *Let me override defaults* and set the validity to
3650 days. Then export the certificate together with its private key as
`go-ssh-signing.p12`, with a password.

Or with OpenSSL:

```bash
openssl req -x509 -newkey rsa:3072 -nodes -days 3650 -subj "/CN=go-ssh Self-Signed" -addext "keyUsage=critical,digitalSignature" -addext "extendedKeyUsage=critical,codeSigning" -keyout key.pem -out cert.pem
```

```bash
openssl pkcs12 -export -legacy -inkey key.pem -in cert.pem -name "go-ssh Self-Signed" -out go-ssh-signing.p12
```

`-legacy` matters with OpenSSL 3 and later: macOS `security import` can't
read the newer .p12 encryption. Keep the .p12 and its password somewhere
safe and delete `key.pem`.

#### The secrets (once)

In the repository's Settings › Secrets and variables › Actions, add:

- `MACOS_CERT_P12`: the .p12 as base64, from `base64 -i go-ssh-signing.p12 | pbcopy`
- `MACOS_CERT_PASSWORD`: its export password

### A release

Actions › **Release** › Run workflow, enter the version without the
`v` (`0.2.0`, or `0.2.0-rc.1` with *pre-release* ticked). The run fails
early if the version is malformed or its tag exists. The bundle's
`CFBundleVersion` is the workflow's run number. If either build fails,
nothing is published; fix it and run the workflow again with the same
version.

### Locally

`make mac-release` does the same on your Mac, with any code-signing identity
in your keychain (`security find-identity -p codesigning` lists them; a
self-signed one shows as not trusted, which codesign doesn't mind):

```bash
make mac-release VERSION=0.2.0 MAC_IDENTITY="go-ssh Self-Signed"
```

`MAC_KEYCHAIN=<path>` takes the identity from that keychain, which must also
be in the search list (`security list-keychains`); `BUILD` sets
`CFBundleVersion`. `make mac-sign` and `make mac-dmg` are the steps on
their own.

The Windows half:

```bash
make windows-release VERSION=0.2.0
```

It writes the version into `rsrc_windows_*.syso` (`make winres`), which are
committed with the default version; restore them afterwards with
`git checkout -- rsrc_windows_*.syso`.

## Sideloading onto an iPhone

The mobile bundle ID is `APPID` in the Makefile (`de.bsgl.gossh`). A free
Apple ID (Xcode's "Personal Team") is enough, with Apple's limits: its
profiles expire after 7 days, and a device takes at most 3 such apps.

Once:

1. Connect the iPhone to the Mac and trust the Mac on the phone. Turn on
   Settings › Privacy & Security › Developer Mode; the phone restarts. (The
   switch shows up only after the phone has been connected to Xcode.)
2. Get a provisioning profile for the bundle ID. In Xcode, create a
   throwaway project (File › New › Project › iOS › App) with Bundle
   Identifier `de.bsgl.gossh` and your Personal Team, choose the iPhone as
   run destination and press Run once. Xcode registers the phone and stores
   the profile in `~/Library/Developer/Xcode/UserData/Provisioning Profiles`.
   Keep the project for renewals.

Then:

```bash
make ios
xcrun devicectl list devices          # the iPhone's name or UDID
make ios-install DEVICE="<name or UDID>"
```

`make ios` signs with `packaging/ios/sign.sh`, which picks the newest
matching profile and prints when it expires. On the first start the phone
refuses the app: trust the developer under Settings › General › VPN & Device
Management, then start it again.

Every 7 days the app stops opening: press Run on the throwaway project to
renew the profile, then `make ios ios-install DEVICE=…` again. The app's
data (config, keys) stays across reinstalls.

`dist/go-ssh.ipa` holds the same signed app, for other sideloading tools.
