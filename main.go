package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"log"
	"os"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// openMapped maps the whole file MAP_SHARED so reads and `:w` writes go
// directly to the file (page cache; the kernel decides flush timing).
// The returned cleanup unmaps and closes; call it on exit.
func openMapped(path string) ([]byte, func(), error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if st.Size() == 0 {
		// mmap requires a non-zero length; an empty file maps to nothing.
		return []byte{}, func() { f.Close() }, nil
	}
	data, err := unix.Mmap(int(f.Fd()), 0, int(st.Size()),
		unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return data, func() {
		unix.Munmap(data)
		f.Close()
	}, nil
}

func GetTermSize() (int, int, error) {
	fd := int(os.Stdout.Fd())
	if !term.IsTerminal(fd) {
		return 0, 0, fmt.Errorf("stdout is not a terminal")
	}

	width, height, err := term.GetSize(fd)
	if err != nil {
		return 0, 0, err
	}

	return width, height, nil
}

func PrintChunk(e *Editor) error {
	_, maxLines, err := GetTermSize()
	if err != nil {
		return err
	}

	if e.state == PopupState {
		return DrawPopup(e.popup) // clears and homes the screen itself
	}

	termHeight := maxLines
	if e.state != NormalState {
		maxLines--
	}

	fmt.Print("\x1b[2J\x1b[H")

	colorOffset := e.offset
	addr := e.offset

	for chunk := range slices.Chunk(e.data[e.offset:], 16) {
		if maxLines <= 0 {
			break
		}

		fmt.Printf("%08x    ", addr)
		// bg state machine: 0 = none, 41 = red (match), 47 = white (current
		// match, overrides red; only while the address is still a match)
		bg, yellowFg := 0, false
		for idx, sub := range chunk {
			if idx > 0 && idx%4 == 0 {
				if bg != 0 {
					fmt.Printf("\x1b[49m")
					bg = 0
				}
				fmt.Printf(" ")
			}
			want := 0
			if e.session.search[colorOffset] {
				want = 41
				if e.session.focused(colorOffset) {
					want = 47
				}
			}
			if want != bg {
				switch want {
				case 47:
					fmt.Printf("\x1b[47m")
				case 41:
					fmt.Printf("\x1b[41m")
				default:
					fmt.Printf("\x1b[49m")
				}
				bg = want
			}

			if _, ok := e.session.changed[colorOffset]; ok {
				if !yellowFg {
					fmt.Printf("\x1b[33m")
					yellowFg = true
				}
			} else if yellowFg {
				fmt.Printf("\x1b[39m")
				yellowFg = false
			}

			fmt.Printf("%02x", sub)

			colorOffset++
		}
		if bg != 0 {
			fmt.Printf("\x1b[49m")
		}
		if yellowFg {
			fmt.Printf("\x1b[39m")
		}
		fmt.Printf("    ")
		abg, ayellowFg := 0, false
		for idx, sub := range chunk {
			want := 0
			if e.session.search[addr+idx] {
				want = 41
				if e.session.focused(addr + idx) {
					want = 47
				}
			}
			if want != abg {
				switch want {
				case 47:
					fmt.Printf("\x1b[47m")
				case 41:
					fmt.Printf("\x1b[41m")
				default:
					fmt.Printf("\x1b[49m")
				}
				abg = want
			}

			if _, ok := e.session.changed[addr+idx]; ok {
				if !ayellowFg {
					fmt.Printf("\x1b[33m")
					ayellowFg = true
				}
			} else if ayellowFg {
				fmt.Printf("\x1b[39m")
				ayellowFg = false
			}

			if sub >= 32 && sub <= 127 {
				fmt.Printf("%c", sub)
			} else {
				fmt.Printf(".")
			}
		}
		if abg != 0 {
			fmt.Printf("\x1b[49m")
		}
		if ayellowFg {
			fmt.Printf("\x1b[39m")
		}
		fmt.Printf("\r")

		if maxLines > 1 {
			fmt.Printf("\n")
		}

		maxLines--
		addr += 16
	}

	if e.state != NormalState {
		if e.state == ErrorState {
			fmt.Printf("\x1b[%d;1H\x1b[31m! %s\x1b[39m", termHeight, e.cmdBuff)
		} else {
			fmt.Printf("\x1b[%d;1H%s", termHeight, e.cmdBuff)
			// reposition the cursor if it sits inside the buffer
			if e.cursor < len(e.cmdBuff) {
				fmt.Printf("\x1b[%dD", len(e.cmdBuff)-e.cursor)
			}
		}
	}

	return nil
}

func parseHex(s, name string) (int64, error) {
	if !strings.HasPrefix(s, "0x") {
		return 0, fmt.Errorf("%s requires 0x prefix: %s", name, s)
	}
	v, err := strconv.ParseInt(s[2:], 16, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %w", name, err)
	}
	return v, nil
}

func Execute(cmdBuff []byte, e *Editor) error {
	// the first byte is the ":" prompt (no trailing space), so command
	// names and operands start at index 0 after stripping it
	cmd := strings.Fields(string(cmdBuff[1:]))
	if len(cmd) == 0 {
		return fmt.Errorf("no command")
	}

	// vi-style goto: :0x<addr> scrolls to the row containing <addr>
	if strings.HasPrefix(cmd[0], "0x") {
		address, err := parseHex(cmd[0], "address")
		if err != nil {
			return err
		}
		if address < 0 {
			return fmt.Errorf("address out of bounds: %s", cmd[0])
		}
		aligned := address - address%16 // start of the containing 16-byte row
		if aligned > int64(e.maxOffset) {
			return fmt.Errorf("address out of bounds: %s", cmd[0])
		}
		e.offset = int(aligned)
		return nil
	}

	switch cmd[0] {
	case "b":
		e.offset = 0
	case "e":
		// same fill bound scrolling clamps to: the last screen is always full
		_, height, _ := GetTermSize()
		e.offset = max(0, len(e.data)-16*height)
	case "h":
		e.openPopup(HelpLines())
	case "w":
		// writes go straight to the file through the shared mapping
		if len(cmd) < 4 {
			return fmt.Errorf("usage: w <0x-addr> <0x-value> <0x-size> in hex")
		}

		address, err := parseHex(cmd[1], "address")
		if err != nil {
			return err
		}
		// ParseInt accepts leading +/-; ban signs on the value operand
		if len(cmd[2]) > 2 && (cmd[2][2] == '+' || cmd[2][2] == '-') {
			return fmt.Errorf("value must be non-negative: %s", cmd[2])
		}
		value, err := parseHex(cmd[2], "value")
		if err != nil {
			return err
		}
		size, err := parseHex(cmd[3], "size")
		if err != nil {
			return err
		}
		if size > 8 {
			return fmt.Errorf("size too large: max 8 bytes")
		}
		// overflow-safe bounds: address+size can wrap int64, compare against len-size instead
		if address < 0 || size < 0 || address > int64(len(e.data))-size {
			return fmt.Errorf("write out of bounds")
		}

		// value's literal byte length must equal size exactly — no zero padding,
		// no truncation. Explicit zeros count: 0x00ab is a 2-byte value.
		digits := len(cmd[2]) - 2 // "0x" prefix already validated by parseHex
		if needed := int64((digits + 1) / 2); needed != size {
			return fmt.Errorf("value needs %d bytes but size is %d", needed, size)
		}

		buff := make([]byte, 8)
		binary.LittleEndian.PutUint64(buff, uint64(value))

		for i := range size {
			e.data[address+i] = buff[i]
			e.session.changed[int(address+i)] = buff[i]
		}
	default:
		return fmt.Errorf("unknown command: %s", cmd[0])
	}

	return nil
}

func Search(data []byte, keyword []byte) []int {
	var indexs []int
	offset := 0

	for {
		if offset >= len(data) {
			break
		}

		idx := bytes.Index(data[offset:], keyword)
		if idx == -1 {
			break
		}

		indexs = append(indexs, offset+idx)
		offset += idx + len(keyword)
	}

	return indexs
}

func main() {
	// -h/--help anywhere in the args: print the reference page and exit,
	// before any file or terminal handling
	for _, arg := range os.Args[1:] {
		if arg == "-h" || arg == "--help" {
			for _, line := range HelpLines() {
				fmt.Println(line)
			}
			os.Exit(0)
		}
	}

	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: binedit <file>")
		os.Exit(1)
	}
	path := os.Args[1]
	data, cleanup, err := openMapped(path)
	if err != nil {
		log.Fatal(err)
	}
	defer cleanup()

	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		log.Fatal("stdin is not a terminal")
	}

	oldState, err := term.MakeRaw(fd)
	if err != nil {
		log.Fatal(err)
	}
	defer term.Restore(fd, oldState)

	// Hide cursor
	fmt.Print("\x1b[?25l")
	// Always show cursor again before exiting
	defer fmt.Print("\x1b[?25h")

	e := newEditor(path, data)
	buff := make([]byte, 8) // room for escape sequences (Delete is ESC [ 3 ~, 4 bytes)

	for !e.quitting {
		if err := PrintChunk(e); err != nil {
			log.Fatal(err)
		}

		n, err := os.Stdin.Read(buff)
		if err != nil {
			log.Fatal(err)
		}

		// stdin can deliver several bytes at once; decode and dispatch each key
		for _, k := range decodeKeys(buff, n) {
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
					break
				}
				continue
			}

			// Popup state: Ctrl-C quits; any other keypress closes it
			if e.state == PopupState {
				if k == 3 {
					e.quitting = true
					break
				}
				e.closePopup()
				continue
			}

			if fn, ok := e.keys[e.state][k]; ok {
				fn()
				if e.quitting {
					break
				}
				continue
			}

			// unmapped byte: insert at the cursor in Command/Search states
			if (e.state == CommandState || e.state == SearchState) && k < 128 {
				e.insert(k)
			}
		}
	}
}
