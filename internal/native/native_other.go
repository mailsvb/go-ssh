//go:build !darwin && !windows && !android

package native

import "gioui.org/io/event"

type platform struct{}

func viewHandle(event.Event) (uintptr, bool) { return 0, false }

func (h *Host) attach(uintptr) {}

func (h *Host) openFiles(string) ([]string, error) { return nil, ErrUnsupported }

func (h *Host) openKeyFile(string, string) (string, error) { return "", ErrUnsupported }

func (h *Host) saveFile(string, string) (string, error) { return "", ErrUnsupported }

func (h *Host) beginDrag(DragItem) bool { return false }
