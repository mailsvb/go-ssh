APP     := go-ssh
VERSION ?= 0.1.0
BUILD   ?= 1
DIST    := dist
LDFLAGS := -s -w

# Bundle ID of the macOS app and the mobile builds. APPID must be a valid Java
# package name for Android, and for an iPhone build unique at Apple (a free
# Personal Team registers it).
APPID   ?= de.bsgl.gossh

# App icons. assets/logo.svg is the desktop icon, assets/logo-mobile.svg the
# full-bleed variant that iOS and Android mask themselves. `make icons`
# renders every derived file; those are committed, so the builds need no
# extra tools.
ICON        := assets/appicon.png
MOBILE_ICON := assets/appicon-mobile.png
IOS_ASSETS  := packaging/ios/Assets.xcassets
WINRES      ?= go run github.com/tc-hib/go-winres@v0.3.3

.PHONY: all mac mac-app mac-sign mac-dmg mac-release windows windows-release winres ios ios-install ios-sim android icons test run clean

all: mac windows

# macOS arm64 (native build, Gio needs cgo on macOS)
mac:
	GOOS=darwin GOARCH=arm64 CGO_ENABLED=1 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/$(APP)-darwin-arm64 .

# macOS .app bundle around the arm64 binary
mac-app: mac
	rm -rf $(DIST)/$(APP).app
	mkdir -p $(DIST)/$(APP).app/Contents/MacOS
	mkdir -p $(DIST)/$(APP).app/Contents/Resources
	cp packaging/macos/Info.plist $(DIST)/$(APP).app/Contents/Info.plist
	plutil -replace CFBundleIdentifier -string $(APPID) $(DIST)/$(APP).app/Contents/Info.plist
	plutil -replace CFBundleShortVersionString -string $(VERSION) $(DIST)/$(APP).app/Contents/Info.plist
	plutil -replace CFBundleVersion -string $(BUILD) $(DIST)/$(APP).app/Contents/Info.plist
	cp packaging/macos/AppIcon.icns $(DIST)/$(APP).app/Contents/Resources/AppIcon.icns
	cp $(DIST)/$(APP)-darwin-arm64 $(DIST)/$(APP).app/Contents/MacOS/$(APP)

# Signs go-ssh.app with a code-signing certificate from the keychain, such as
# a self-signed one (see docs/building.md#macos-signing). MAC_IDENTITY is
# its name or SHA-1 hash; MAC_KEYCHAIN optionally names the keychain to take
# it from. That keychain must be in the search list too (security
# list-keychains), or codesign may not find the certificate chain. No hardened
# runtime: that only matters for notarization, which a self-signed certificate
# cannot get.
MAC_IDENTITY ?=
MAC_KEYCHAIN ?=
CODESIGN     = codesign --force --timestamp=none --sign "$(MAC_IDENTITY)" $(if $(MAC_KEYCHAIN),--keychain "$(MAC_KEYCHAIN)")
mac-sign: mac-app
	@test -n "$(MAC_IDENTITY)" || { echo 'usage: make mac-sign MAC_IDENTITY="<certificate name or SHA-1>" (see: security find-identity -p codesigning)' >&2; exit 1; }
	$(CODESIGN) $(DIST)/$(APP).app
	codesign --verify --strict --verbose=2 $(DIST)/$(APP).app

# Signed disk image with the app and an Applications link to drag it onto.
MAC_DMG := $(DIST)/$(APP)-$(VERSION)-macos-arm64.dmg
DMG_DIR := $(DIST)/dmg
mac-dmg: mac-sign
	rm -rf $(DMG_DIR) $(MAC_DMG)
	mkdir -p $(DMG_DIR)
	cp -R $(DIST)/$(APP).app $(DMG_DIR)/
	ln -s /Applications $(DMG_DIR)/Applications
	hdiutil create -volname $(APP) -fs HFS+ -format UDZO -ov -srcfolder $(DMG_DIR) $(MAC_DMG)
	rm -rf $(DMG_DIR)
	$(CODESIGN) $(MAC_DMG)
	codesign --verify --strict --verbose=2 $(MAC_DMG)

# The macOS release: signed app and disk image. The GitHub workflow
# .github/workflows/release.yml runs this with VERSION and BUILD set.
mac-release: mac-dmg
	@echo "Built $(MAC_DMG)"

# Windows x86_64 (Gio's Windows backend is pure Go, so this cross-compiles).
# The icon comes from rsrc_windows_*.syso, which go build links on its own.
windows:
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS) -H windowsgui" -o $(DIST)/$(APP)-windows-amd64.exe .

# Windows icon and version resources (rsrc_windows_*.syso) for VERSION.
# `make icons` runs it too; the files it writes are committed.
winres:
	$(WINRES) simply --arch amd64,arm64 --out rsrc --icon $(ICON) --manifest none \
		--product-version $(VERSION) --file-version $(VERSION) \
		--product-name $(APP) --file-description $(APP) --original-filename $(APP).exe

# The Windows release: the x86_64 .exe with VERSION in its file properties.
# The GitHub workflow .github/workflows/release.yml runs this with VERSION
# set. It rewrites the committed rsrc_windows_*.syso with that version; after
# a local run, `git checkout -- rsrc_windows_*.syso` restores them.
WIN_EXE := $(DIST)/$(APP)-$(VERSION)-windows-amd64.exe
windows-release: winres
	$(MAKE) windows
	cp $(DIST)/$(APP)-windows-amd64.exe $(WIN_EXE)
	@echo "Built $(WIN_EXE)"

# Mobile builds (APPID: see the top).
IOS_MIN := 15.0
GOGIO   ?= go run gioui.org/cmd/gogio@v0.10.3

# iOS device .app (and .ipa) for sideloading, signed with a development
# provisioning profile for $(APPID) from Xcode (see packaging/ios/sign.sh and
# the README). Built like ios-sim rather than with gogio, because the binary
# needs the SDK 26 mark (see ios-sim) before it is signed.
IOS_DIR := $(DIST)/ios
IOS_TMP := $(IOS_DIR)/tmp
IOS_APP := $(IOS_DIR)/$(APP).app
ios:
	rm -rf $(IOS_APP) $(IOS_DIR)/Payload
	mkdir -p $(IOS_APP) $(IOS_TMP)
	CGO_ENABLED=1 GOOS=ios GOARCH=arm64 \
	CC="$$(xcrun --sdk iphoneos -f clang) -target arm64-apple-ios$(IOS_MIN) -isysroot $$(xcrun --sdk iphoneos --show-sdk-path)" \
	CGO_LDFLAGS="-target arm64-apple-ios$(IOS_MIN)" \
	go build -trimpath -ldflags "$(LDFLAGS) -X gioui.org/app.ID=$(APPID)" -o $(IOS_TMP)/$(APP) .
	xcrun vtool -set-build-version ios $(IOS_MIN) 26.0 -replace -output $(IOS_APP)/$(APP) $(IOS_TMP)/$(APP)
	chmod +x $(IOS_APP)/$(APP)
	cp packaging/ios/Info.plist $(IOS_APP)/Info.plist
	plutil -replace CFBundleIdentifier -string $(APPID) $(IOS_APP)/Info.plist
	plutil -replace CFBundleSupportedPlatforms -json '["iPhoneOS"]' $(IOS_APP)/Info.plist
	plutil -replace DTPlatformName -string iphoneos $(IOS_APP)/Info.plist
	plutil -replace UIRequiredDeviceCapabilities -json '["arm64"]' $(IOS_APP)/Info.plist
	xcrun actool $(IOS_ASSETS) --compile $(IOS_APP) \
		--platform iphoneos --minimum-deployment-target $(IOS_MIN) \
		--target-device iphone --target-device ipad --app-icon AppIcon \
		--output-partial-info-plist $(IOS_TMP)/assets.plist >/dev/null
	packaging/ios/sign.sh $(IOS_APP) $(APPID)
	mkdir -p $(IOS_DIR)/Payload
	cp -R $(IOS_APP) $(IOS_DIR)/Payload/
	rm -f $(DIST)/$(APP).ipa
	cd $(IOS_DIR) && zip -qry ../$(APP).ipa Payload
	rm -rf $(IOS_DIR)/Payload

# Installs and starts the device build on an attached iPhone. DEVICE is its
# name or UDID, as `xcrun devicectl list devices` shows it.
ios-install:
	@test -n "$(DEVICE)" || { echo 'usage: make ios-install DEVICE="<name or UDID>" (see: xcrun devicectl list devices)' >&2; exit 1; }
	xcrun devicectl device install app --device "$(DEVICE)" $(IOS_APP)
	xcrun devicectl device process launch --device "$(DEVICE)" $(APPID)

# iOS Simulator .app for Apple Silicon. gogio only builds x86_64 simulator
# apps, so this links for the arm64 simulator directly, with two fixes:
# - Gio picks its simulator Metal shaders only on amd64; a patched copy of
#   gioui.org/shader, used through a temporary go.mod, picks them on arm64
#   too. The project's go.mod stays untouched.
# - Gio has no UIScene life cycle, which iOS 27 requires of apps built with
#   the iOS 27 SDK, so the binary is marked as built with SDK 26.
# Install it with
#   xcrun simctl install booted $(DIST)/ios-sim/$(APP).app
SIM_TMP := $(DIST)/ios-sim/tmp
ios-sim:
	mkdir -p $(DIST)/ios-sim/$(APP).app $(SIM_TMP)
	chmod -R u+w $(SIM_TMP)
	cp -R "$$(go list -m -f '{{.Dir}}' gioui.org/shader)/." $(SIM_TMP)/shader
	chmod -R u+w $(SIM_TMP)/shader
	sed -i '' 's/runtime.GOARCH == "amd64"/true/' $(SIM_TMP)/shader/gio/shaders.go
	cp go.mod $(SIM_TMP)/go.mod
	cp go.sum $(SIM_TMP)/go.sum
	printf '\nreplace gioui.org/shader => %s\n' "$(CURDIR)/$(SIM_TMP)/shader" >> $(SIM_TMP)/go.mod
	CGO_ENABLED=1 GOOS=ios GOARCH=arm64 \
	CC="$$(xcrun --sdk iphonesimulator -f clang) -target arm64-apple-ios$(IOS_MIN)-simulator -isysroot $$(xcrun --sdk iphonesimulator --show-sdk-path)" \
	CGO_LDFLAGS="-target arm64-apple-ios$(IOS_MIN)-simulator" \
	go build -trimpath -modfile $(SIM_TMP)/go.mod -ldflags "$(LDFLAGS) -X gioui.org/app.ID=$(APPID)" -o $(SIM_TMP)/$(APP) .
	xcrun vtool -set-build-version iossim $(IOS_MIN) 26.0 -replace -output $(DIST)/ios-sim/$(APP).app/$(APP) $(SIM_TMP)/$(APP)
	chmod +x $(DIST)/ios-sim/$(APP).app/$(APP)
	cp packaging/ios/Info.plist $(DIST)/ios-sim/$(APP).app/Info.plist
	plutil -replace CFBundleIdentifier -string $(APPID) $(DIST)/ios-sim/$(APP).app/Info.plist
	xcrun actool $(IOS_ASSETS) --compile $(DIST)/ios-sim/$(APP).app \
		--platform iphonesimulator --minimum-deployment-target $(IOS_MIN) \
		--target-device iphone --target-device ipad --app-icon AppIcon \
		--output-partial-info-plist $(SIM_TMP)/assets.plist >/dev/null
	codesign --force --sign - $(DIST)/ios-sim/$(APP).app

# Android .apk via gogio; needs ANDROID_HOME with the platform tools and
# an NDK (sdkmanager "ndk;<version>").
android:
	$(GOGIO) -target android -arch arm64,amd64 -minsdk 28 -appid $(APPID) -name $(APP) -icon $(MOBILE_ICON) -o $(DIST)/$(APP).apk .

# Regenerates the icon files from the SVGs in assets/. Needs rsvg-convert
# (brew install librsvg) and iconutil (macOS). The macOS sizes are rendered
# straight from the SVG, which keeps the small ones crisp.
ICONSET := $(DIST)/AppIcon.iconset
icons:
	rsvg-convert -w 1024 -h 1024 assets/logo.svg -o $(ICON)
	rsvg-convert -w 1024 -h 1024 assets/logo-mobile.svg -o $(MOBILE_ICON)
	mkdir -p $(ICONSET)
	for s in 16 32 128 256 512; do \
		rsvg-convert -w $$s -h $$s assets/logo.svg -o $(ICONSET)/icon_$${s}x$${s}.png; \
		rsvg-convert -w $$((s*2)) -h $$((s*2)) assets/logo.svg -o $(ICONSET)/icon_$${s}x$${s}@2x.png; \
	done
	iconutil -c icns -o packaging/macos/AppIcon.icns $(ICONSET)
	cp $(MOBILE_ICON) $(IOS_ASSETS)/AppIcon.appiconset/AppIcon.png
	$(MAKE) winres

test:
	go vet ./...
	go test ./...

run:
	go run .

clean:
	rm -rf $(DIST)
