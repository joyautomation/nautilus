package alarm

import (
	"errors"
	"time"
)

// FileJournal is the controller's (filejournal.go): the playground keeps
// its journal in memory, and does not carry the file one's code.
type FileJournal struct{}

var errNoFileJournal = errors.New("a journal file is not in this build of nautilus (the playground keeps the journal in memory); " +
	"use sink: ring, or run the controller (naut run)")

// NewFile refuses: there is no journal file in the playground.
func NewFile(string) (*FileJournal, error) { return nil, errNoFileJournal }

func (*FileJournal) Append(Event) error { return errNoFileJournal }

func (*FileJournal) Query(_, _ time.Time, _ Filter) ([]Event, error) { return nil, errNoFileJournal }

func (*FileJournal) Health() JournalHealth { return JournalHealth{} }

func (*FileJournal) Close() error { return nil }
