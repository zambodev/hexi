package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math/bits"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"time"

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

	// Serial consoles (PL011 et al.) have no window: TIOCGWINSZ succeeds with
	// zeros there. A zero-height terminal would render an empty page, so fall
	// back to conventional dimensions — the tty is real, just unwindowed.
	// Genuinely tiny positive sizes are left alone (user's choice).
	if width <= 0 || height <= 0 {
		width, height = 80, 24
	}

	return width, height, nil
}

// dataRows is the number of hex lines a page shows below the header row:
// the fixed label line consumes one terminal row in every non-popup state.
func dataRows(height int) int { return max(0, height-1) }

const headerLabel = "ADDRESS" // first-column text of the fixed header row

// endianLabel names the byte order of the right-margin readout — always the
// opposite of the running CPU's native order (probe: LSB of 1 lands at [0]).
var endianLabel = func() string {
	var b [2]byte
	binary.NativeEndian.PutUint16(b[:], 1)
	if b[0] == 1 { // little-endian host -> show the big-endian rendering
		return "BIG ENDIAN"
	}
	return "LITTLE ENDIAN"
}()

// SGR sequences used by dumpPage — preallocated so per-byte highlight state
// transitions are plain slice appends, not format calls.
var (
	sgrRed    = []byte("\x1b[41m") // red bg: search hit
	sgrWhite  = []byte("\x1b[47m") // white bg: current match (overrides red)
	sgrBgOff  = []byte("\x1b[49m")
	sgrYellow = []byte("\x1b[33m") // yellow fg: byte written by :w
	sgrFgOff  = []byte("\x1b[39m")
	sgrRev    = []byte("\x1b[7m") // reverse video: the one-second :0x flash row
	sgrRevOff = []byte("\x1b[27m")
)

// flashDur is how long a :0x goto keeps its target row reversed.
const flashDur = time.Second

const hexDigits = "0123456789abcdef"

// appendHexByte appends v as two lowercase hex digits, allocation-free.
func appendHexByte(dst []byte, v byte) []byte {
	return append(dst, hexDigits[v>>4], hexDigits[v&15])
}

// appendAddr appends v in lowercase hex padded to at least 8 digits, zero-allocation.
func appendAddr(dst []byte, v uint64) []byte {
	width := max(8, (bits.Len64(v)+3)/4)
	start := len(dst)
	dst = slices.Grow(dst, width)[:start+width]
	for i := start; i < len(dst); i++ {
		dst[i] = '0'
	}
	pos := start + width
	for v > 0 {
		pos--
		dst[pos] = hexDigits[v&15]
		v >>= 4
	}
	return dst
}

// renderBuf is dumpPage's reusable frame scratch: capacity stays at the largest
// page ever rendered, so steady-state frames allocate nothing.
var renderBuf []byte

var frameModel screenModel // cached screen for the gated diff renderer (render_diff.go)

func PrintChunk(e *Editor) error {
	width, height, err := GetTermSize()
	if err != nil {
		return err
	}

	if e.state == PopupState {
		frameModel.valid = false  // popup clears+homes behind our back; next frame repaints in full
		return DrawPopup(e.popup) // clears and homes the screen itself
	}

	renderBuf = dumpPage(renderBuf[:0], e, height, width)
	if diffRender {
		out := frameModel.renderDiff(renderBuf, height, width, e.state)
		if out == nil {
			return nil // nothing changed — write nothing at all
		}
		_, _ = os.Stdout.Write(out)
		return nil
	}
	// ONE write per frame — thousands of small writes after the clear-screen sequence trickle out visibly and flicker.
	_, _ = os.Stdout.Write(renderBuf)
	return nil
}

// dumpPage renders one full hex-dump page of e into dst and returns the
// extended slice — it reuses dst's capacity, so the result aliases dst and is
// valid only until the next call. height is the terminal row count; the first
// row is a fixed pane-label header, non-Normal states additionally reserve the
// last row for the command/error line. The -r readout repeats each data row's
// bytes in host-opposite order on the right (with both panes' highlights), but
// only when that column fits the width. Golden tests in render_bench_test.go
// pin the exact output bytes.
func dumpPage(dst []byte, e *Editor, height, width int) []byte {
	termHeight := height
	lines := dataRows(height)
	if e.state != NormalState {
		lines--
	}

	dst = append(dst, "\x1b[2J\x1b[H"...)

	colorOffset := e.offset
	addr := e.offset
	phys := uint64(int64(e.offset) + e.base) // address column: physical in memory mode

	// header row: label every pane; the readout gets a fourth label only when
	// its widest line (gap + 4 groups of 8 hex digits, mirroring the hex pane) fits.
	addrW := max(8, (bits.Len64(phys)+3)/4)
	showReadout := e.revEndian && addrW+4+35+4+16+2+35 <= width

	dst = append(dst, headerLabel...)
	for i := len(headerLabel); i < addrW; i++ {
		dst = append(dst, ' ')
	}
	dst = append(dst, "    HEX"...)
	for i := 3; i < 35; i++ { // pad the hex pane so ASCII starts at its data column
		dst = append(dst, ' ')
	}
	dst = append(dst, "    ASCII"...)
	for i := 5; i < 16; i++ {
		dst = append(dst, ' ')
	}
	if showReadout {
		dst = append(dst, "  "...)
		dst = append(dst, endianLabel...)
	}
	dst = append(dst, '\r')
	if lines > 0 {
		dst = append(dst, '\n')
	}

	for chunk := range slices.Chunk(e.data[e.offset:], 16) {
		if lines <= 0 {
			break
		}

		// the :0x flash row renders whole-reversed and plain: per-byte search/
		// changed highlights are suppressed for its frames only
		flash := e.flashRow == addr
		if flash {
			dst = append(dst, sgrRev...)
		}

		dst = appendAddr(dst, phys)
		dst = append(dst, "    "...)

		// bg state machine: 0 = none, 41 = red (match), 47 = white (current
		// match, overrides red; only while the address is still a match)
		bg, yellowFg := 0, false
		for idx, sub := range chunk {
			if idx > 0 && idx%4 == 0 {
				if bg != 0 {
					dst = append(dst, sgrBgOff...)
					bg = 0
				}
				dst = append(dst, ' ') // group separator: close open highlights first so separators never get painted
			}
			want := 0
			if !flash && e.session.search[colorOffset] {
				want = 41
				if e.session.focused(colorOffset) {
					want = 47
				}
			}
			if want != bg {
				switch want {
				case 47:
					dst = append(dst, sgrWhite...)
				case 41:
					dst = append(dst, sgrRed...)
				default:
					dst = append(dst, sgrBgOff...)
				}
				bg = want
			}

			if _, ok := e.session.changed[colorOffset]; ok && !flash {
				if !yellowFg {
					dst = append(dst, sgrYellow...)
					yellowFg = true
				}
			} else if yellowFg {
				dst = append(dst, sgrFgOff...)
				yellowFg = false
			}

			dst = appendHexByte(dst, sub)

			colorOffset++
		}
		if bg != 0 {
			dst = append(dst, sgrBgOff...)
		}
		if yellowFg {
			dst = append(dst, sgrFgOff...)
		}
		dst = append(dst, "    "...)
		abg, ayellowFg := 0, false
		for idx, sub := range chunk {
			want := 0
			if !flash && e.session.search[addr+idx] {
				want = 41
				if e.session.focused(addr + idx) {
					want = 47
				}
			}
			if want != abg {
				switch want {
				case 47:
					dst = append(dst, sgrWhite...)
				case 41:
					dst = append(dst, sgrRed...)
				default:
					dst = append(dst, sgrBgOff...)
				}
				abg = want
			}

			if _, ok := e.session.changed[addr+idx]; ok && !flash {
				if !ayellowFg {
					dst = append(dst, sgrYellow...)
					ayellowFg = true
				}
			} else if ayellowFg {
				dst = append(dst, sgrFgOff...)
				ayellowFg = false
			}

			if sub >= 32 && sub < 127 { // DEL renders as nothing on terminals -> treat as '.'
				dst = append(dst, sub)
			} else {
				dst = append(dst, '.')
			}
		}
		if abg != 0 {
			dst = append(dst, sgrBgOff...)
		}
		if ayellowFg {
			dst = append(dst, sgrFgOff...)
		}

		if showReadout {
			n := min(16, len(chunk)) // clamp the word near end of mapping
			var rev [16]byte
			for i, b := range chunk[:n] {
				rev[n-1-i] = b
			}
			dst = append(dst, "  "...)
			// same highlight scheme as both panes: each readout byte takes its
			// search/changed state from its source offset addr+(n-1-i)
			rbg, ryellowFg := 0, false
			for i := range n {
				if i > 0 && i%4 == 0 {
					if rbg != 0 {
						dst = append(dst, sgrBgOff...)
						rbg = 0
					}
					dst = append(dst, ' ') // separator: close open backgrounds first
				}
				off := addr + n - 1 - i
				want := 0
				if !flash && e.session.search[off] {
					want = 41
					if e.session.focused(off) {
						want = 47
					}
				}
				if want != rbg {
					switch want {
					case 47:
						dst = append(dst, sgrWhite...)
					case 41:
						dst = append(dst, sgrRed...)
					default:
						dst = append(dst, sgrBgOff...)
					}
					rbg = want
				}

				if _, ok := e.session.changed[off]; ok && !flash {
					if !ryellowFg {
						dst = append(dst, sgrYellow...)
						ryellowFg = true
					}
				} else if ryellowFg {
					dst = append(dst, sgrFgOff...)
					ryellowFg = false
				}

				dst = appendHexByte(dst, rev[i])
			}
			if rbg != 0 {
				dst = append(dst, sgrBgOff...)
			}
			if ryellowFg {
				dst = append(dst, sgrFgOff...)
			}
		}

		if flash {
			dst = append(dst, sgrRevOff...)
		}
		dst = append(dst, '\r')

		if lines > 1 {
			dst = append(dst, '\n')
		}

		lines--
		addr += 16
		phys += 16
	}

	if e.state != NormalState {
		dst = append(dst, "\x1b["...)
		dst = strconv.AppendInt(dst, int64(termHeight), 10)
		dst = append(dst, ";1H"...)
		if e.state == ErrorState {
			dst = append(dst, "\x1b[31m! "...)
			dst = append(dst, e.cmdBuff...)
			dst = append(dst, "\x1b[39m"...)
		} else {
			dst = append(dst, e.cmdBuff...)
			// reposition the cursor if it sits inside the buffer
			if e.cursor < len(e.cmdBuff) {
				dst = append(dst, "\x1b["...)
				dst = strconv.AppendUint(dst, uint64(len(e.cmdBuff)-e.cursor), 10)
				dst = append(dst, "D"...)
			}
		}
	}

	return dst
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

// parseFrequency parses -f/--frequency milliseconds (>= minWatchFreqMs).
func parseFrequency(s string) (time.Duration, error) {
	ms, err := strconv.Atoi(s)
	if err != nil || ms < 0 {
		return 0, fmt.Errorf("invalid frequency: %s", s)
	}
	if ms < minWatchFreqMs {
		return 0, fmt.Errorf("frequency must be >= %d ms", minWatchFreqMs)
	}
	return time.Duration(ms) * time.Millisecond, nil
}

func Execute(cmdBuff []byte, e *Editor) error {
	// the first byte is the ":" prompt (no trailing space), so command
	// names and operands start at index 0 after stripping it
	cmd := strings.Fields(string(cmdBuff[1:]))
	if len(cmd) == 0 {
		return fmt.Errorf("no command")
	}

	// vi-style goto: :0x<addr> centers the row containing <addr> (like zz)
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
		e.offset = e.alignScroll(int(aligned))
		e.flashRow = int(aligned) // reverse-video flash marks the target for one second
		e.flashGen++              // even a repeat goto re-arms the expiry
		return nil
	}

	switch cmd[0] {
	case "b":
		e.offset = 0
	case "e":
		// same fill bound scrolling clamps to: the last screen is always full
		_, height, _ := GetTermSize()
		e.offset = max(0, len(e.data)-16*dataRows(height))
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

		// value bytes are laid out in the running CPU's native order — files and
		// live memory alike (little-endian on x86-64/arm; flips on BE archs)
		var buff [8]byte
		binary.NativeEndian.PutUint64(buff[:], uint64(value))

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
	freqArg := ""    // -f/--frequency <ms>: watcher refresh period; empty = default
	reverse := false // -r/--reverse-endian: right-margin byte-order readout
	positional := ""
	for i := 1; i < len(os.Args); i++ {
		arg := os.Args[i]
		switch {
		case arg == "-r" || arg == "--reverse-endian":
			reverse = true // boolean flag: never consumes the next argument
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
		case arg == "-f" || arg == "--frequency":
			i++
			if i >= len(os.Args) {
				flagDie("missing value for %s", arg)
			}
			freqArg = os.Args[i]
		case strings.HasPrefix(arg, "--frequency="):
			freqArg = arg[len("--frequency="):]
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

	watchFreq := defaultWatchInterval // -f/--frequency validated up front, like the other flags
	if freqArg != "" {
		var perr error
		watchFreq, perr = parseFrequency(freqArg)
		if perr != nil {
			flagDie("%v", perr)
		}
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

	// Alternate screen buffer on startup: it has no scrollback, so wheeling up
	// during a session shows nothing but hexi's page — on every terminal.
	fmt.Print("\x1b[?25l\x1b[?1049h")
	// On exit: show the cursor, return to the main buffer, clear it + its
	// scrollback, then home — PS1 must start at the top-left, not wherever the
	// saved main-buffer cursor sits.
	defer fmt.Print("\x1b[?25h\x1b[?1049l\x1b[2J\x1b[3J\x1b[H")

	e := newEditor(path, data)
	if reverse {
		e.revEndian = true
	}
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
	e.watch = newWatcher(data, &e.dataMu, watchFreq)
	defer e.watch.Stop()

	// stdin is read on its own goroutine so the main loop can wake on watcher events too. A read error means stdin is gone: hand the loop a nil batch to quit cleanly through the defers (terminal restore and cleanup still run).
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
	// in raw mode. Every catchable fatal signal belongs here — SIGKILL/SIGSTOP
	// are uncatchable by definition, no program can clean up for those. Ctrl-C
	// itself arrives as a 0x03 byte in raw mode and is an ordinary quit key
	// handled by the editor, never lands here.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, unix.SIGINT, unix.SIGTERM, unix.SIGHUP, unix.SIGQUIT, unix.SIGABRT)
	defer signal.Stop(sigs)

	// Terminal resizes arrive as SIGWINCH: no state to update — PrintChunk at
	// the loop top re-reads the window size and repaints.
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, unix.SIGWINCH)
	defer signal.Stop(winch)

	// the :0x goto flash expires on its own timer: a new goto re-arms it (the
	// generation counter distinguishes fresh flashes from unrelated keypresses),
	// firing clears flashRow so the loop-top repaint renders the row normally
	flashT := time.NewTimer(flashDur)
	flashT.Stop() // created stopped; armed on each goto only
	var flashSeen int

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
			if e.flashRow >= 0 && e.flashGen != flashSeen {
				flashSeen = e.flashGen
				if !flashT.Reset(flashDur) {
					select { // drop a fire already queued — the new arm owns C now
					case <-flashT.C:
					default:
					}
				}
			}
		case <-e.watch.Events():
			// the mapping changed underneath (another process, DMA into /dev/mem):
			// drop yellow for bytes whose value no longer matches — the mmap is
			// the source of truth — then repaint via PrintChunk at loop top
			e.session.syncChanged(e.data)
		case <-sigs:
			e.quitting = true // defers restore the terminal before exit
		case <-winch:
			// resized — fall through to loop top, PrintChunk picks up new dims
		case <-flashT.C:
			e.flashRow = -1 // expiry — fall through to the repaint without flash
		}
	}
}
