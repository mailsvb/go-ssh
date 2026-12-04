APP     := go-ssh
DIST    := dist
LDFLAGS := -s -w

.PHONY: all mac mac-app windows test run clean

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

test:
	go vet ./...
	go test ./...

run:
	go run .

clean:
	rm -rf $(DIST)
