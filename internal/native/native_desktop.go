//go:build !ios && !android

package native

import "gioui.org/io/event"

func (h *Host) platformInit()             {}
func (h *Host) platformEvent(event.Event) {}

func (h *Host) finishSave(string, error) error { return nil }
