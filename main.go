// Command go-ssh is a lean graphical SSH client.
package main

import (
	"log"
	"os"

	"gioui.org/app"
	"gioui.org/unit"

	"go-ssh/internal/ui"
)

func main() {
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
