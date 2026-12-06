APP     := go-ssh
DIST    := dist
LDFLAGS := -s -w

.PHONY: all mac mac-app windows ios ios-sim android test run clean

all: mac windows

# macOS arm64 (native build, Gio needs cgo on macOS)
mac:
	GOOS=darwin GOARCH=arm64 CGO_ENABLED=1 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/$(APP)-darwin-arm64 .

# macOS .app bundle around the arm64 binary
mac-app: mac
	rm -rf $(DIST)/$(APP).app
	mkdir -p $(DIST)/$(APP).app/Contents/MacOS
	cp packaging/macos/Info.plist $(DIST)/$(APP).app/Contents/Info.plist
	cp $(DIST)/$(APP)-darwin-arm64 $(DIST)/$(APP).app/Contents/MacOS/$(APP)

# Windows x86_64 (Gio's Windows backend is pure Go, so this cross-compiles)
windows:
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS) -H windowsgui" -o $(DIST)/$(APP)-windows-amd64.exe .

# Mobile builds. APPID must be a valid Java package name for Android.
APPID   ?= local.gossh
IOS_MIN := 15.0
GOGIO   ?= go run gioui.org/cmd/gogio@v0.10.3

# iOS device .ipa via gogio; needs an Apple signing identity and a
# provisioning profile for $(APPID) in Xcode.
ios:
	$(GOGIO) -target ios -arch arm64 -minsdk 15 -appid $(APPID) -name $(APP) -o $(DIST)/$(APP).ipa .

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
	codesign --force --sign - $(DIST)/ios-sim/$(APP).app

# Android .apk via gogio; needs ANDROID_HOME with the platform tools and
# an NDK (sdkmanager "ndk;<version>").
android:
	$(GOGIO) -target android -arch arm64,amd64 -minsdk 28 -appid $(APPID) -name $(APP) -o $(DIST)/$(APP).apk .

test:
	go vet ./...
	go test ./...

run:
	go run .

clean:
	rm -rf $(DIST)
