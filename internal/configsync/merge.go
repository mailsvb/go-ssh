package configsync

import (
	"strconv"
	"strings"

	"go-ssh/internal/config"
)

// Conflict is a connection both sides changed in the same field to
// different values. The local value was kept.
type Conflict struct {
	Label  string
	Fields []string
}

// key identifies a connection the way config.Connection.Same does.
func key(c config.Connection) string {
	return c.User + "@" + strings.ToLower(c.Host) + ":" + strconv.Itoa(c.Port)
}

func index(list []config.Connection) map[string]config.Connection {
	m := make(map[string]config.Connection, len(list))
	for _, c := range list {
		m[key(c)] = c
	}
	return m
}

// Merge combines the local and the remote connections, both changed from
// base, the connections as last synced. Per field, a change on one side
// wins over the unchanged other side; where both changed a field to
// different values, the local value is kept and reported as a conflict.
//
// A connection missing on one side was deleted there: it is dropped if the
// other side left it as it was in base, and kept if the other side changed
// it. A connection without a base entry on both sides was added on both,
// and is merged as if base had it empty.
//
// The operating system is found out by the app, not set by the user: it
// causes no conflict, and finding it does not count as a change that keeps
// a connection the other side deleted.
//
// The result has the local order, followed by the connections that only
// the remote side has, in its order.
func Merge(base, local, remote []config.Connection) ([]config.Connection, []Conflict) {
	b, r := index(base), index(remote)
	var out []config.Connection
	var conflicts []Conflict
	seen := make(map[string]bool, len(local))

	for _, l := range local {
		k := key(l)
		if seen[k] {
			continue // a duplicate in the local file
		}
		seen[k] = true
		bc, inBase := b[k]
		rc, inRemote := r[k]
		switch {
		case inRemote:
			if !inBase {
				bc = config.Connection{Host: l.Host, Port: l.Port, User: l.User}
			}
			m, fields := merge3(bc, l, rc)
			out = append(out, m)
			if len(fields) > 0 {
				conflicts = append(conflicts, Conflict{Label: l.Label(), Fields: fields})
			}
		case inBase && unchanged(l, bc):
			// deleted remotely, unchanged here: gone
		default:
			// new here, or changed here after the remote side deleted it
			out = append(out, l.Clone())
		}
	}
	for _, rc := range remote {
		k := key(rc)
		if seen[k] {
			continue
		}
		seen[k] = true
		if bc, inBase := b[k]; inBase && unchanged(rc, bc) {
			continue // deleted here, unchanged remotely: gone
		}
		out = append(out, rc.Clone())
	}
	return out, conflicts
}

// unchanged reports whether the user left c as it was in base.
func unchanged(c, base config.Connection) bool {
	c.OS = base.OS
	return c.Equal(base)
}

// merge3 merges one connection field by field. Host, port and user are its
// key; the local spelling of the host is kept.
func merge3(b, l, r config.Connection) (config.Connection, []string) {
	m := l.Clone()
	var conflicts []string
	str := func(name string, bv, lv, rv string, dst *string) {
		switch {
		case lv == rv, rv == bv:
			*dst = lv
		case lv == bv:
			*dst = rv
		default:
			*dst = lv
			conflicts = append(conflicts, name)
		}
	}
	str("alias", b.Alias, l.Alias, r.Alias, &m.Alias)
	str("password", b.Password, l.Password, r.Password, &m.Password)
	str("private key", b.PrivateKey, l.PrivateKey, r.PrivateKey, &m.PrivateKey)
	str("key passphrase", b.KeyPassphrase, l.KeyPassphrase, r.KeyPassphrase, &m.KeyPassphrase)
	switch {
	case config.SameHostKey(l.HostKey, r.HostKey), config.SameHostKey(r.HostKey, b.HostKey):
	case config.SameHostKey(l.HostKey, b.HostKey):
		m.HostKey = r.Clone().HostKey
	default:
		conflicts = append(conflicts, "host key")
	}
	// A version that does not know the field drops it, so a missing value
	// never replaces a known one.
	if l.OS == "" || (l.OS == b.OS && r.OS != "") {
		m.OS = r.OS
	}
	return m, conflicts
}

// SameSet reports whether a and b hold the same connections, in any order.
func SameSet(a, b []config.Connection) bool {
	if len(a) != len(b) {
		return false
	}
	m := index(a)
	if len(m) != len(a) || len(index(b)) != len(b) {
		return false
	}
	for _, c := range b {
		o, ok := m[key(c)]
		if !ok || !o.Equal(c) {
			return false
		}
	}
	return true
}
