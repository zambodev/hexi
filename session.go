package main

// Session holds per-session operation state: the current search and all edits.
type Session struct {
	search  map[int]bool // file-relative address of every byte covered by the current search
	changed map[int]byte // file-relative address -> value written by :w
}

func newSession() *Session {
	return &Session{
		search:  map[int]bool{},
		changed: map[int]byte{},
	}
}