package native

// The tray is the app's icon in the macOS menu bar or the Windows
// notification area. A click on it opens the window; its menu has Open,
// Connect with the stored connections, and Exit. An app has one tray.

// TrayHandler receives what the user picks in the tray. The calls come from
// a platform thread and must not block.
type TrayHandler interface {
	// TrayOpen asks for the window.
	TrayOpen()
	// TrayConnect asks for a session to the connection with the given ID.
	TrayConnect(id string)
	// TrayExit asks to end the app.
	TrayExit()
}

// TrayConnection is an entry of the Connect menu.
type TrayConnection struct {
	ID   string // handed to TrayConnect
	Name string // shown in the menu
}

// The texts of the menu.
const (
	trayTextOpen    = "Open"
	trayTextConnect = "Connect"
	trayTextExit    = "Exit"
	// Shown disabled in the Connect menu when it has no entries.
	trayTextLocked = "Unlock go-ssh first"
	trayTextEmpty  = "No saved connections"
)

// trayPlaceholder is the text of an empty Connect menu.
func trayPlaceholder(locked bool) string {
	if locked {
		return trayTextLocked
	}
	return trayTextEmpty
}
