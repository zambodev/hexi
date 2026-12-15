package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// openMapped maps the whole file MAP_SHARED so reads and `:w` writes go
// directly to the file (page cache; the kernel decides flush timing). A file
// we lack write permission for falls back to a read-only mapping: hexi then
// browses it normally and `:w` reports "read only file" instead of refusing
// to open at all. writable tells the caller which mode the mapping is in.
// The returned cleanup unmaps and closes; call it on exit.
func openMapped(path string) (data []byte, cleanup func(), writable bool, err error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	writable = true
	if errors.Is(err, fs.ErrPermission) {
		f, err = os.OpenFile(path, os.O_RDONLY, 0)
		writable = false
	}
	if err != nil {
		return nil, nil, false, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, writable, err
	}
	if st.Size() == 0 {
		// mmap requires a non-zero length; an empty file maps to nothing.
		return []byte{}, func() { f.Close() }, writable, nil
	}
	data, err = unix.Mmap(int(f.Fd()), 0, int(st.Size()), mapProt(writable), unix.MAP_SHARED)
	if err != nil {
		f.Close()
		return nil, nil, writable, err
	}
	return data, func() {
		unix.Munmap(data)
		f.Close()
	}, writable, nil
}

// mapProt picks the mmap protection for a (possibly read-only) shared mapping:
// writing a PROT_READ mapping would SIGSEGV, so gate it on writability.
func mapProt(writable bool) int {
	if !writable {
		return unix.PROT_READ
	}
	return unix.PROT_READ | unix.PROT_WRITE
}

// openMem maps a physical memory region through /dev/mem (memtool-style).
// addr is snapped down to its page boundary because mmap offsets must be
// aligned; base is the mapping's actual physical start so callers can
// translate between physical and data-relative addresses. Writes go straight
// to hardware through the shared mapping — unless /dev/mem denies write
// access (not root), in which case it falls back to a read-only viewer with
// writable=false, same as openMapped.
func openMem(addr, size int64) (data []byte, base int64, cleanup func(), writable bool, err error) {
	f, err := os.OpenFile("/dev/mem", os.O_RDWR, 0)
	writable = true
	if errors.Is(err, fs.ErrPermission) {
		f, err = os.OpenFile("/dev/mem", os.O_RDONLY, 0)
		writable = false
	}
	if err != nil {
		return nil, 0, nil, false, err
	}
	pageSize := int64(os.Getpagesize())
	base = addr - addr%pageSize
	data, err = unix.Mmap(int(f.Fd()), base, int(size), mapProt(writable), unix.MAP_SHARED)
	if err != nil {
		f.Close()
		return nil, 0, nil, writable, err
	}
	return data, base, func() {
		unix.Munmap(data)
		f.Close()
	}, writable, nil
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
	phys := int64(e.offset) + e.base // address column: physical in memory mode

	for chunk := range slices.Chunk(e.data[e.offset:], 16) {
		if maxLines <= 0 {
			break
		}

		fmt.Printf("%08x    ", phys)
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
		phys += 16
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

// flagDie prints a CLI usage/parse error to stderr and exits 1.
func flagDie(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "hexi: "+format+"\n", a...)
	os.Exit(1)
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
		// operands are physical addresses in memory mode (no-op for files)
		address -= e.base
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
		if e.readOnly {
			return fmt.Errorf("read only file")
		}
		// writes go straight to the file through the shared mapping
		if len(cmd) < 4 {
			return fmt.Errorf("usage: w <0x-addr> <0x-value> <0x-size> in hex")
		}

		address, err := parseHex(cmd[1], "address")
		if err != nil {
			return err
		}
		// operands are physical addresses in memory mode (no-op for files)
		address -= e.base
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

		// Lock against the watcher's CRC pass so a poll can't observe a torn write;
		// then re-baseline it — our own writes must not fire external-change events.
		e.dataMu.Lock()
		for i := range size {
			e.data[address+i] = buff[i]
			e.session.changed[int(address+i)] = buff[i]
		}
		e.dataMu.Unlock()
		e.watch.Resync()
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

	// -m/--memory <0xaddr> + -s/--size switch to /dev/mem memory mode;
	// the first non-flag argument stays the file (extra args ignored, as before)
	memArg, sizeArg := "", ""
	memSet, sizeSet, hasFile := false, false, false
	positional := ""
	for i := 1; i < len(os.Args); i++ {
		arg := os.Args[i]
		switch {
		case arg == "-m" || arg == "--memory":
			i++
			if i >= len(os.Args) {
				flagDie("missing value for %s", arg)
			}
			memArg, memSet = os.Args[i], true
		case strings.HasPrefix(arg, "--memory="):
			memArg, memSet = arg[len("--memory="):], true
		case arg == "-s" || arg == "--size":
			i++
			if i >= len(os.Args) {
				flagDie("missing value for %s", arg)
			}
			sizeArg, sizeSet = os.Args[i], true
		case strings.HasPrefix(arg, "--size="):
			sizeArg, sizeSet = arg[len("--size="):], true
		default:
			if !hasFile {
				positional, hasFile = arg, true
			}
		}
	}

	if memSet && hasFile {
		flagDie("cannot combine a file argument with -m")
	}
	if sizeSet && !memSet {
		flagDie("-s requires -m <0xaddr>")
	}
	if memSet && !sizeSet {
		flagDie("usage: hexi -m <0xaddr> -s <hexsize>")
	}

	var data []byte
	var cleanup func()
	base := int64(0)
	writable := false // set by whichever open path succeeds; gates :w via e.readOnly
	memAddr := int64(0)
	path := ""
	var err error
	switch {
	case memSet:
		var perr error
		memAddr, perr = parseHex(memArg, "address")
		if perr != nil {
			flagDie("%v", perr)
		}
		if memAddr < 0 {
			flagDie("address must be non-negative: %s", memArg)
		}
		size, perr := parseHex(sizeArg, "size")
		if perr != nil {
			flagDie("%v", perr)
		}
		if size <= 0 {
			flagDie("size must be positive: %s", sizeArg)
		}
		data, base, cleanup, writable, err = openMem(memAddr, size)
		path = "/dev/mem"
	case hasFile:
		data, cleanup, writable, err = openMapped(positional)
		path = positional
	default:
		fmt.Fprintln(os.Stderr, "usage: hexi <file>")
		os.Exit(1)
	}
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
	if !writable {
		e.readOnly = true // :w reports "read only file"; browsing/searching work as usual
	}
	if memSet {
		e.base = base
		// open on the 16-byte row containing addr (like :0x), clamped to window
		idx := int(memAddr - base)
		e.offset = min(idx-idx%16, e.maxOffset)
	}
	// Watch for external changes to the mapping; defer order matters: Stop runs
	// before cleanup's munmap (LIFO), since the watcher reads data until stopped —
	// and Stop itself joins the goroutine, so no CRC pass outlives it.
	e.watch = newWatcher(data, &e.dataMu)
	defer e.watch.Stop()

	// stdin is read on its own goroutine so the main loop can also wake on
	// watcher events instead of blocking in Read forever. A read error means
	// stdin is gone (hangup/IO failure): hand the main loop a nil batch to quit
	// cleanly through the defers — terminal restore and cleanup still run,
	// unlike the old log.Fatal here which died mid-raw-mode.
	keys := make(chan []Key)
	go func() {
		buff := make([]byte, 8) // room for escape sequences (Delete is ESC [ 3 ~, 4 bytes)
		for {
			n, err := os.Stdin.Read(buff)
			if err != nil {
				keys <- nil
				return
			}
			keys <- decodeKeys(buff, n)
		}
	}()

	// Termination signals (kill, session end): leave via the normal quit path so
	// the defers restore the terminal and show the cursor again instead of dying
	// in raw mode. Ctrl-C itself arrives as a 0x03 byte in raw mode and is an
	// ordinary quit key handled by the editor, never lands here.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, unix.SIGINT, unix.SIGTERM, unix.SIGHUP)
	defer signal.Stop(sigs)

	for !e.quitting {
		if err := PrintChunk(e); err != nil {
			log.Fatal(err)
		}

		select {
		case batch := <-keys:
			if batch == nil {
				e.quitting = true // stdin reader gave up — clean exit via defers
				continue
			}
			e.handleKeys(batch)
		case <-e.watch.Events():
			// the mapping changed underneath (another process, DMA into /dev/mem):
			// drop yellow for bytes whose value no longer matches — the mmap is
			// the source of truth — then repaint via PrintChunk at loop top
			e.session.syncChanged(e.data)
		case <-sigs:
			e.quitting = true // defers restore the terminal before exit
		}
	}
}
