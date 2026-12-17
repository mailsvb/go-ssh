// Command go-ssh is a lean graphical SSH client.
package main

import (
	"log"
	"os"

	"gioui.org/app"
	"gioui.org/unit"

	"go-ssh/internal/config"
	"go-ssh/internal/native"
	"go-ssh/internal/ui"
)

func main() {
	// A copy that runs on with its window closed is shown instead of
	// starting another one.
	if loc, err := config.Locate(); err == nil && native.ActivateRunning(loc.Dir) {
		return
	}
	go func() {
		w := new(app.Window)
		w.Option(
			app.Title(ui.AppName),
			app.Size(unit.Dp(1280), unit.Dp(800)),
			app.MinSize(unit.Dp(640), unit.Dp(480)),
			app.Maximized.Option(),
		)
		if err := ui.Run(w); err != nil {
			log.Fatal(err)
		}
		os.Exit(0)
	}()
	app.Main()
}
