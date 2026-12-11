[← Back to README](../README.md)

# Building go-ssh

Targets: macOS arm64 and Windows x86_64, plus iOS and Android (untested on
devices yet, see [Phones and tablets](usage.md#phones-and-tablets)).

```bash
make mac       # dist/go-ssh-darwin-arm64
make mac-app   # dist/go-ssh.app (bundle around the arm64 binary)
make windows   # dist/go-ssh-windows-amd64.exe (cross-compiles from macOS)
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
