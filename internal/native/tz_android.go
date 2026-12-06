//go:build android

package native

import (
	"os/exec"
	"strings"
)

func systemTimeZone() string {
	out, err := exec.Command("/system/bin/getprop", "persist.sys.timezone").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
