package server

import (
	"context"
	"time"

	"github.com/joyautomation/nautilus/auth/users"
)

// userDirectory is the part of *users.Store the server calls. It is an
// interface so the browser playground, which never has a users file, does
// not link the store (the parser, the diff, the pins) just because Server
// has a field of its type; only wireUsers (not built for js) converts one.
// A nil userDirectory is "no users file".
type userDirectory interface {
	OnChange(fn func(by string, changes []users.Change))
	OnHealth(fn func(error))
	CatchUp()
	Reload() // re-read the files now (the tests and Run poll it)
	Run(ctx context.Context)
	Path() string
	Current() *users.File
	Err() error
	TokenUser(token string) (string, bool)
	ReloadOnMiss(seen *users.File) bool
	Pin(name string) (users.Pin, bool, error)
	PinFirst(name, issuer, subject string, now time.Time) (pin users.Pin, fresh bool, err error)
	SignedOut(principal string) (time.Time, bool, error)
}
