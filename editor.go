package main

import (
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"sync"
)

type State int

const (
	NormalState State = iota
	CommandState
	SearchState
	ErrorState
	PopupState // generic centered popup (e.g. :h help); any key closes it
)

// Editor holds the whole editor state plus the per-state key maps:
// keys[state][keyToken] -> handler.
type Editor struct {
	path string
	// mapped without write permission (open fell back to read-only): browsing,
	// search and navigation work as usual, but :w reports "read only file".
	readOnly bool
	// -r/--reverse-endian: show each row's bytes in host-opposite order on
	// the right margin, with search/change highlights like both panes.
	revEndian bool
	base      int64 // physical start of the mapped region (memory mode); 0 for files.
	// Displayed/command addresses are base + data-relative index.
	data []byte // MAP_SHARED mapping of the file — `:w` writes go straight to disk
	// dataMu guards the one concurrent pair touching data: :w writes (main
	// goroutine) vs the watcher's CRC reads. Everything else that reads/writes
	// data or session maps is main-goroutine-only and needs no lock.
	dataMu    sync.RWMutex
	watch     *Watcher // external-change watcher; set by main before the loop starts
	state     State
	offset    int
	maxOffset int // last row start containing data — goto error bound / focusOn floor
	session   *Session
	popup     []string // content lines shown while state == PopupState
	cmdBuff   []byte
	cursor    int
	quitting  bool
	// flashRow: data-relative row start the :0x goto marks with a one-second
	// reverse-video flash as a glance target; -1 when no flash is active.
	flashRow int
	flashGen int // bumped per goto so the loop re-arms even for equal rows
	keys     map[State]map[Key]func()
}

func newEditor(path string, data []byte) *Editor {
	e := &Editor{
		path:     path,
		data:     data,
		state:    NormalState,
		flashRow: -1,
		// start of the last 16-byte row that contains data (Go's integer division
		// truncates toward zero, so an empty mapping yields 0) — every row below
		// this renders at least one byte and is a valid scroll/goto destination
		maxOffset: (max(0, len(data)) - 1) / 16 * 16,
		session:   newSession(),
		cmdBuff:   make([]byte, 0, 128),
	}

	e.keys = map[State]map[Key]func(){
		NormalState: {
			'q':     e.quit,
			3:       e.quit,
			'j':     e.scrollDown,
			'k':     e.scrollUp,
			'n':     e.nextMatch,
			'p':     e.prevMatch,
			keyDown: e.scrollDown,
			keyUp:   e.scrollUp,
			':':     e.enterCommand,
			'/':     e.enterSearch,
		},
		CommandState: {
			27:        e.cancel,
			3:         e.cancel,
			127:       e.backspace,
			8:         e.backspace,
			keyDelete: e.deleteAt,
			keyLeft:   e.cursorLeft,
			keyRight:  e.cursorRight,
			13:        e.submitCommand,
		},
		SearchState: {
			27:        e.cancel,
			3:         e.cancel,
			127:       e.backspace,
			8:         e.backspace,
			keyDelete: e.deleteAt,
			keyLeft:   e.cursorLeft,
			keyRight:  e.cursorRight,
			13:        e.submitSearch,
		},
	}

	return e
}

// openPopup shows lines in a centered popup box (PopupState); any keypress
// closes it again. Reusable for future popups — no help-specific state here.
func (e *Editor) openPopup(lines []string) {
	e.popup = lines
	e.state = PopupState
	fmt.Print("\x1b[?25l") // hide cursor; :h comes from Command state where it was shown
}

// closePopup returns to Normal state and drops the popup content.
func (e *Editor) closePopup() {
	e.popup = nil
	e.state = NormalState
}

// dismissError clears the error line; any keypress does it.
func (e *Editor) dismissError() {
	e.cancel()
}

func (e *Editor) quit() {
	e.quitting = true
}

func (e *Editor) scrollDown() {
	_, height, _ := GetTermSize()
	full := max(0, len(e.data)-16*dataRows(height)) // smallest offset that still fills the screen
	if e.offset < full {
		e.offset = min(e.offset+16, full) // land exactly on full, never past it
	}
}

func (e *Editor) scrollUp() {
	e.offset -= 16
	if e.offset < 0 {
		e.offset = 0
	}
}

// alignScroll centers target's row in the page (vim zz): offset lands so the
// row sits around dataRows/2 down. Clamped to [0, full] — near file start the
// target stays nearer the top, and past `full` the screen never goes blank.
func (e *Editor) alignScroll(target int) int {
	_, height, _ := GetTermSize()
	rows := dataRows(height)
	offset := target - 16*(rows/2)
	if full := max(0, len(e.data)-16*rows); offset > full {
		offset = full // fill priority: never scroll past the last filling page
	}
	return max(offset, 0)
}

// focusOn highlights addr (white) and centers its row on screen: it scrolls
// only when addr is outside the currently rendered window. The scroll is
// row-aligned, like the :0x goto command.
func (e *Editor) focusOn(addr int) {
	e.session.focus = addr
	_, height, _ := GetTermSize() // data capacity is every row except the header
	if addr >= e.offset && addr < e.offset+16*dataRows(height) {
		return // already visible: don't scroll
	}
	aligned := addr - addr%16 // start of the containing 16-byte row
	if aligned > e.maxOffset {
		aligned = e.maxOffset
	}
	e.offset = e.alignScroll(aligned)
}

// nextMatch ('n' in Normal state) jumps to the next search match after the
// current focus, wrapping around; with no active search it is a no-op.
func (e *Editor) nextMatch() {
	m := e.session.matches
	if len(m) == 0 {
		return
	}
	next := -1
	for _, start := range m {
		if start > e.session.focus {
			next = start
			break
		}
	}
	if next == -1 {
		next = m[0] // wrap around
	}
	e.focusOn(next)
}

// prevMatch ('p' in Normal state) jumps to the previous search match before
// the current focus, wrapping around; with no active search it is a no-op.
func (e *Editor) prevMatch() {
	m := e.session.matches
	if len(m) == 0 {
		return
	}
	prev := -1
	for i := len(m) - 1; i >= 0; i-- {
		if m[i] < e.session.focus {
			prev = m[i]
			break
		}
	}
	if prev == -1 {
		prev = m[len(m)-1] // wrap around
	}
	e.focusOn(prev)
}

func (e *Editor) enterCommand() {
	e.state = CommandState
	e.cmdBuff = append(e.cmdBuff, ":"...)
	e.cursor = 1
	fmt.Print("\x1b[?25h")
}

func (e *Editor) enterSearch() {
	e.state = SearchState
	e.cmdBuff = append(e.cmdBuff, "/"...)
	e.cursor = 1
	fmt.Print("\x1b[?25h")
}

// cancel leaves Command/Search state (also used to dismiss errors).
func (e *Editor) cancel() {
	e.cmdBuff = e.cmdBuff[:0]
	e.cursor = 0
	e.state = NormalState
	fmt.Print("\x1b[?25l")
}

func (e *Editor) backspace() {
	if e.cursor > 1 {
		e.cmdBuff = slices.Delete(e.cmdBuff, e.cursor-1, e.cursor)
		e.cursor--
	}
}

func (e *Editor) deleteAt() {
	if e.cursor > 1 && e.cursor < len(e.cmdBuff) {
		e.cmdBuff = slices.Delete(e.cmdBuff, e.cursor, e.cursor+1)
	}
}

func (e *Editor) cursorLeft() {
	if e.cursor > 1 {
		e.cursor--
	}
}

func (e *Editor) cursorRight() {
	if e.cursor < len(e.cmdBuff) {
		e.cursor++
	}
}

// insert places an unmapped printable byte at the cursor.
func (e *Editor) insert(k Key) {
	e.cmdBuff = slices.Insert(e.cmdBuff, e.cursor, byte(k))
	e.cursor++
}

// handleKeys dispatches one decoded stdin batch; quitting mid-batch drops the remaining tokens.
func (e *Editor) handleKeys(keys []Key) {
	for _, k := range keys {
		// Error state: ':'/'/' switch straight into that mode, Ctrl-C
		// quits; any other keypress just dismisses the error
		if e.state == ErrorState {
			switch k {
			case ':':
				e.dismissError()
				e.enterCommand()
			case '/':
				e.dismissError()
				e.enterSearch()
			case 3:
				e.dismissError()
				e.quitting = true
			default:
				e.dismissError()
			}
			if e.quitting {
				return
			}
			continue
		}

		// Popup state: Ctrl-C quits; any other keypress closes it
		if e.state == PopupState {
			if k == 3 {
				e.quitting = true
				return
			}
			e.closePopup()
			continue
		}

		if fn, ok := e.keys[e.state][k]; ok {
			fn()
			if e.quitting {
				return
			}
			continue
		}

		// unmapped byte: insert at the cursor in Command/Search states
		if (e.state == CommandState || e.state == SearchState) && k < 128 {
			e.insert(k)
		}
	}
}

func (e *Editor) submitCommand() {
	err := Execute(e.cmdBuff, e)
	e.cmdBuff = e.cmdBuff[:0]
	e.cursor = 0
	if err != nil {
		e.cmdBuff = append(e.cmdBuff, err.Error()...)
		e.state = ErrorState
	} else if e.state == CommandState {
		// don't clobber states a command set itself (e.g. :h -> PopupState)
		e.state = NormalState
	}
	fmt.Print("\x1b[?25l")
}

func (e *Editor) submitSearch() {
	kw := string(e.cmdBuff[1:])
	e.cmdBuff = e.cmdBuff[:0]
	e.cursor = 0

	var keyword []byte
	var err error
	if kw == "" {
		e.cmdBuff = append(e.cmdBuff, "no keyword"...)
		e.state = ErrorState
	} else if strings.HasPrefix(kw, "0x") {
		keyword, err = hex.DecodeString(kw[2:])
		// empty keyword (bare "0x") would make Search loop forever
		if err != nil || len(keyword) == 0 {
			e.cmdBuff = append(e.cmdBuff, fmt.Sprintf("invalid hex keyword: %q", kw)...)
			e.state = ErrorState
		}
	} else {
		keyword = []byte(kw)
	}

	if e.state != ErrorState {
		// rebuild the search state; error paths above leave it untouched
		e.session.matches = Search(e.data, keyword)
		e.session.search = map[int]bool{}
		for _, idx := range e.session.matches {
			for i := range len(keyword) {
				e.session.search[idx+i] = true
			}
		}
		e.state = NormalState

		if len(e.session.search) == 0 {
			e.session.matches = nil
			e.session.focus = -1
			e.session.focusLen = 0
			e.cmdBuff = append(e.cmdBuff, fmt.Sprintf("%v not found", keyword)...)
			e.state = ErrorState
		} else {
			// white-highlight the whole first match at/after the current offset
			// (span [focus, focus+focusLen)), wrapping to the first match when
			// all are above the view, and centering it in the page off-screen
			e.session.focusLen = len(keyword)
			e.session.focus = e.session.matches[0]
			for _, m := range e.session.matches {
				if m >= e.offset {
					e.session.focus = m
					break
				}
			}
			e.focusOn(e.session.focus)
		}
	}

	fmt.Print("\x1b[?25l")
}
