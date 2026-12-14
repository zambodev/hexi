package main

// Session holds per-session operation state: the current search and all edits.
type Session struct {
	search   map[int]bool // file-relative address of every byte covered by the current search
	matches  []int        // sorted match-start addresses of the current search
	focus    int          // address of the white-highlighted current match (-1 = none)
	focusLen int          // length of that match in bytes (0 when no active search)
	changed  map[int]byte // file-relative address -> value written by :w
}

// focused reports whether pos belongs to the white-highlighted current match.
func (s *Session) focused(pos int) bool {
	return s.focus >= 0 && pos >= s.focus && pos < s.focus+s.focusLen
}

func newSession() *Session {
	return &Session{
		search:  map[int]bool{},
		focus:   -1,
		changed: map[int]byte{},
	}
}
