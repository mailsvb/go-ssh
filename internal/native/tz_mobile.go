//go:build ios || android

package native

import (
	"time"
	_ "time/tzdata" // phones have no zoneinfo files Go can read
)

// Go finds the local time zone through $TZ or /etc/localtime, which apps
// on iOS and Android do not get, so times would show in UTC. Ask the
// system for its zone instead.
func init() {
	if name := systemTimeZone(); name != "" {
		if loc, err := time.LoadLocation(name); err == nil {
			time.Local = loc
		}
	}
}
