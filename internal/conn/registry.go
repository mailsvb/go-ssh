package conn

import (
	"slices"
	"strconv"
	"sync"
)

// Meta is how a connection is presented to users of a Registry.
type Meta struct {
	Name string // alias, or user@host
	User string
	Host string
	Port int
}

// Open is a connection in a Registry.
type Open struct {
	// ID names the connection for as long as the app runs; a later
	// connection never gets the same one.
	ID string
	Meta
	Conn *Conn
}

// Registry knows the connections that are open. The zero value is ready to
// use. It is safe for concurrent use.
type Registry struct {
	mu   sync.Mutex
	next int
	open []Open
}

// Add lists cn until it ends, and returns its ID.
func (r *Registry) Add(cn *Conn, m Meta) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next++
	id := strconv.Itoa(r.next)
	r.open = append(r.open, Open{ID: id, Meta: m, Conn: cn})
	go func() {
		<-cn.Done()
		r.mu.Lock()
		defer r.mu.Unlock()
		r.open = slices.DeleteFunc(r.open, func(o Open) bool { return o.ID == id })
	}()
	return id
}

// List returns the open connections, oldest first.
func (r *Registry) List() []Open {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.open)
}

// Get returns the connection with the given ID.
func (r *Registry) Get(id string) (Open, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := slices.IndexFunc(r.open, func(o Open) bool { return o.ID == id })
	if i < 0 {
		return Open{}, false
	}
	return r.open[i], true
}
