// Package inputs holds a container that takes inputs, apart from the main
// conformance container so that the latter's NewRoot keeps its signature.
package inputs

import "github.com/gonewx/godi"

//go:generate go run github.com/gonewx/godi/cmd/godi-gen -pkg inputs -out container_gen.go .

// Conn is an input that has a Close method.
type Conn struct{ Closed int }

// Close counts how often the connection was closed.
func (c *Conn) Close() error { c.Closed++; return nil }

// Namer is registered both as an input and as a singleton.
type Namer interface{ Name() string }

// Fixed is a Namer with a constant name.
type Fixed string

// Name returns the name.
func (f Fixed) Name() string { return string(f) }

// Store depends on an input.
type Store struct {
	Conn  *Conn
	Names []Namer
}

// NewStore returns a Store on conn.
func NewStore(conn *Conn, names []Namer) *Store { return &Store{Conn: conn, Names: names} }

// Session is a scoped service that depends on an input.
type Session struct{ Conn *Conn }

// NewSession returns a Session on conn.
func NewSession(conn *Conn) *Session { return &Session{Conn: conn} }

func register() {
	var r godi.Registry
	godi.AddInput[*Conn](&r)
	godi.AddInput[Namer](&r)
	godi.AddSingletonFactory[Namer](&r, func(godi.Provider) Namer { return Fixed("built") })
	godi.AddSingleton[*Store, Store](&r)
	godi.AddScoped[*Session, Session](&r)
}

var _ = register
