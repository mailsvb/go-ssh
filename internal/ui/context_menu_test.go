package ui

import (
	"slices"
	"testing"
	"time"
)

func TestTabMenuItems(t *testing.T) {
	always := []tabAction{actDownloadHistory, actCloseSession}
	for _, tc := range []struct {
		st   keyState
		want []tabAction
	}{
		{keyUnknown, always},
		{keyChecking, always},
		{keyUnsupported, always},
		{keyDone, always},
		{keySupported, append([]tabAction{actSetupKey}, always...)},
		{keySettingUp, append([]tabAction{actSettingUpKey}, always...)},
	} {
		if got := tabMenuItems(tc.st); !slices.Equal(got, tc.want) {
			t.Errorf("state %d: got %v want %v", tc.st, got, tc.want)
		}
	}
}

func TestHistoryFileName(t *testing.T) {
	now := time.Date(2026, 12, 3, 15, 4, 0, 0, time.UTC)
	for tab, want := range map[string]string{
		"alice@host":       "alice@host 2026-12-03 1504.txt",
		"alice@host:2222":  "alice@host_2222 2026-12-03 1504.txt",
		"bob@[fe80::1]:22": "bob@_fe80__1__22 2026-12-03 1504.txt",
		"a/b\\c":           "a_b_c 2026-12-03 1504.txt",
		"":                 "session 2026-12-03 1504.txt",
	} {
		if got := historyFileName(tab, now); got != want {
			t.Errorf("%q: got %q want %q", tab, got, want)
		}
	}
}

func TestKeyComment(t *testing.T) {
	c := keyComment(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC))
	if len(c) < len("go-ssh 2026-12-03") || c[:6] != "go-ssh" || c[len(c)-10:] != "2026-12-03" {
		t.Fatalf("comment %q", c)
	}
}
