//go:build ios || (!darwin && !windows)

package native

// There is no tray here, so closing the window ends the app.

func (h *Host) StartTray(TrayHandler, string) {}

func (h *Host) HasTray() bool { return false }

func (h *Host) StopTray() {}

func (h *Host) SetTrayConnections([]TrayConnection, bool) {}

func (h *Host) ShowWindow() {}

func (h *Host) HideWindow() {}

func ActivateRunning(instance string) bool { return false }
