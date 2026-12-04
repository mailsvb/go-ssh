package ui

import "testing"

func TestTabLabel(t *testing.T) {
	cases := []struct {
		user, host string
		port       int
		want       string
	}{
		{"alice", "server.example.com", 22, "alice@server.example.com"},
		{"root", "10.0.0.1", 2222, "root@10.0.0.1:2222"},
		{"bob", "fe80::1", 22, "bob@fe80::1"},
		{"bob", "fe80::1", 2200, "bob@[fe80::1]:2200"},
	}
	for _, c := range cases {
		if got := tabLabel(c.user, c.host, c.port); got != c.want {
			t.Errorf("tabLabel(%q, %q, %d) = %q, want %q", c.user, c.host, c.port, got, c.want)
		}
	}
}

func TestNextActive(t *testing.T) {
	cases := []struct {
		name                       string
		active, removed, remaining int
		want                       int
	}{
		{"last tab closed", 0, 0, 0, -1},
		{"connect screen stays", -1, 1, 2, -1},
		{"tab left of shown", 2, 0, 2, 1},
		{"tab right of shown", 0, 2, 2, 0},
		{"shown tab, has left neighbour", 2, 2, 2, 1},
		{"shown first tab", 0, 0, 2, 0},
		{"shown middle tab", 1, 1, 2, 0},
	}
	for _, c := range cases {
		if got := nextActive(c.active, c.removed, c.remaining); got != c.want {
			t.Errorf("%s: nextActive(%d, %d, %d) = %d, want %d", c.name, c.active, c.removed, c.remaining, got, c.want)
		}
	}
}
