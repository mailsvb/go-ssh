package configsync

import "go-ssh/internal/config"

// MergeSerial combines the serial connections of both sides the way Merge
// does the SSH ones. The device is their key.
func MergeSerial(base, local, remote []config.SerialConnection) ([]config.SerialConnection, []Conflict) {
	b, r := indexSerial(base), indexSerial(remote)
	var out []config.SerialConnection
	var conflicts []Conflict
	seen := make(map[string]bool, len(local))
	for _, l := range local {
		if seen[l.Device] {
			continue
		}
		seen[l.Device] = true
		bc, inBase := b[l.Device]
		rc, inRemote := r[l.Device]
		switch {
		case inRemote:
			m, fields := mergeSerial3(bc, l, rc)
			out = append(out, m)
			if len(fields) > 0 {
				conflicts = append(conflicts, Conflict{Label: l.Name(), Fields: fields})
			}
		case inBase && l == bc:
			// deleted remotely, unchanged here: gone
		default:
			out = append(out, l)
		}
	}
	for _, rc := range remote {
		if seen[rc.Device] {
			continue
		}
		seen[rc.Device] = true
		if bc, inBase := b[rc.Device]; inBase && rc == bc {
			continue // deleted here, unchanged remotely: gone
		}
		out = append(out, rc)
	}
	return out, conflicts
}

func mergeSerial3(b, l, r config.SerialConnection) (config.SerialConnection, []string) {
	m := l
	var conflicts []string
	note := func(name string, conflict bool) {
		if conflict {
			conflicts = append(conflicts, name)
		}
	}
	note("alias", pick(&m.Alias, b.Alias, r.Alias))
	pick(&m.Product, b.Product, r.Product) // found out by the app
	note("baud rate", pick(&m.Baud, b.Baud, r.Baud))
	note("data bits", pick(&m.DataBits, b.DataBits, r.DataBits))
	note("parity", pick(&m.Parity, b.Parity, r.Parity))
	note("stop bits", pick(&m.StopBits, b.StopBits, r.StopBits))
	return m, conflicts
}

// pick merges one field. local holds this side's value and gets the merged
// one. It reports whether both sides changed the field differently; then the
// local value stays.
func pick[T comparable](local *T, base, remote T) (conflict bool) {
	switch {
	case *local == remote || remote == base:
		return false
	case *local == base:
		*local = remote
		return false
	}
	return true
}

func indexSerial(list []config.SerialConnection) map[string]config.SerialConnection {
	m := make(map[string]config.SerialConnection, len(list))
	for _, c := range list {
		m[c.Device] = c
	}
	return m
}

// SameSerial reports whether a and b hold the same serial connections, in
// any order.
func SameSerial(a, b []config.SerialConnection) bool {
	m := indexSerial(a)
	if len(a) != len(b) || len(m) != len(a) || len(indexSerial(b)) != len(b) {
		return false
	}
	for _, c := range b {
		if o, ok := m[c.Device]; !ok || o != c {
			return false
		}
	}
	return true
}
