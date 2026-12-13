package main

import (
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
)

type State int

const (
	NormalState State = iota
	CommandState
	SearchState
	ErrorState
)

// Editor holds the whole editor state plus the per-state key maps:
// keys[state][keyToken] -> handler.
type Editor struct {
	path      string
	data      []byte
	state     State
	offset    int
	maxOffset int // largest scrollable offset: max(0, len(data)-17)
	session   *Session
	cmdBuff   []byte
	cursor    int
	quitting  bool
	keys      map[State]map[Key]func()
}

func newEditor(path string, data []byte) *Editor {
	e := &Editor{
		path:      path,
		data:      data,
		state:     NormalState,
		maxOffset: max(0, len(data)-17),
		session:   newSession(),
		cmdBuff:   make([]byte, 0, 128),
	}

	e.keys = map[State]map[Key]func(){
		NormalState: {
			'q':       e.quit,
			'j':       e.scrollDown,
			'k':       e.scrollUp,
			keyDown:   e.scrollDown,
			keyUp:     e.scrollUp,
			':':       e.enterCommand,
			'/':       e.enterSearch,
		},
		CommandState: {
			27:        e.cancel,
			127:       e.backspace,
			8:         e.backspace,
			keyDelete: e.deleteAt,
			keyLeft:   e.cursorLeft,
			keyRight:  e.cursorRight,
			13:        e.submitCommand,
		},
		SearchState: {
			27:        e.cancel,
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

// dismissError clears the error line; any keypress does it.
func (e *Editor) dismissError() {
	e.cancel()
}

func (e *Editor) quit() {
	e.quitting = true
}

func (e *Editor) scrollDown() {
	if e.offset < e.maxOffset {
		e.offset += 16
	}
}

func (e *Editor) scrollUp() {
	e.offset -= 16
	if e.offset < 0 {
		e.offset = 0
	}
}

func (e *Editor) enterCommand() {
	e.state = CommandState
	e.cmdBuff = append(e.cmdBuff, ": "...)
	e.cursor = 2
	fmt.Print("\x1b[?25h")
}

func (e *Editor) enterSearch() {
	e.state = SearchState
	e.cmdBuff = append(e.cmdBuff, "/ "...)
	e.cursor = 2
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
	if e.cursor > 2 {
		e.cmdBuff = slices.Delete(e.cmdBuff, e.cursor-1, e.cursor)
		e.cursor--
	}
}

func (e *Editor) deleteAt() {
	if e.cursor > 2 && e.cursor < len(e.cmdBuff) {
		e.cmdBuff = slices.Delete(e.cmdBuff, e.cursor, e.cursor+1)
	}
}

func (e *Editor) cursorLeft() {
	if e.cursor > 2 {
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

func (e *Editor) submitCommand() {
	err := Execute(e.cmdBuff, e)
	e.cmdBuff = e.cmdBuff[:0]
	e.cursor = 0
	if err != nil {
		e.cmdBuff = append(e.cmdBuff, err.Error()...)
		e.state = ErrorState
	} else {
		e.state = NormalState
	}
	fmt.Print("\x1b[?25l")
}

func (e *Editor) submitSearch() {
	kw := string(e.cmdBuff[2:])
	e.cmdBuff = e.cmdBuff[:0]
	e.cursor = 0

	var keyword []byte
	var err error
	if kw == "" {
		e.cmdBuff = append(e.cmdBuff, "no keyword"...)
		e.state = ErrorState
	} else if strings.HasPrefix(kw, "0x") {
		keyword, err = hex.DecodeString(kw[2:])
		if err != nil {
			e.cmdBuff = append(e.cmdBuff, fmt.Sprintf("invalid hex keyword: %q", kw)...)
			e.state = ErrorState
		}
	} else {
		keyword = []byte(kw)
	}

	if e.state != ErrorState {
		// rebuild the per-byte search map; error paths above leave it untouched
		e.session.search = map[int]bool{}
		for _, idx := range Search(e.data, keyword) {
			for i := range len(keyword) {
				e.session.search[idx+i] = true
			}
		}
		e.state = NormalState

		if len(e.session.search) == 0 {
			e.cmdBuff = append(e.cmdBuff, fmt.Sprintf("%v not found", keyword)...)
			e.state = ErrorState
		}
	}

	fmt.Print("\x1b[?25l")
}