//go:build ios

package native

/*
#cgo LDFLAGS: -framework CoreFoundation
#include <CoreFoundation/CoreFoundation.h>

// tzName writes the IANA name of the system time zone to buf.
static int tzName(char *buf, int n) {
	CFTimeZoneRef tz = CFTimeZoneCopySystem();
	if (tz == NULL) {
		return 0;
	}
	Boolean ok = CFStringGetCString(CFTimeZoneGetName(tz), buf, n, kCFStringEncodingUTF8);
	CFRelease(tz);
	return ok;
}
*/
import "C"

import "unsafe"

func systemTimeZone() string {
	var buf [128]C.char
	if C.tzName(&buf[0], C.int(len(buf))) == 0 {
		return ""
	}
	return C.GoString((*C.char)(unsafe.Pointer(&buf[0])))
}
