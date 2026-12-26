package main

// HelpLines returns the reference page shown by `hexi -h`/`--help` on the
// CLI and by the in-app :h popup. Shared single source; keep lines short
// (<= ~72 chars) so they fit an 80-column terminal without wrapping.
func HelpLines() []string {
	return []string{
		"hexi - a vim-like hex editor",
		"",
		"usage: hexi [-r] <file>",
		"       hexi -m <0xaddr> -s <size>",
		"           memory mode: map physical memory via /dev/mem;",
		"           addresses shown and typed (:w/:0x) are physical",
		"",
		"-r, --reverse-endian",
		"        show each row's 16 bytes in host-opposite byte order on the",
		"        right margin (hidden automatically on narrow terminals)",
		"",
		"Modes:",
		"  Normal   j/k or arrows scroll, n/p next/prev match,",
		"           : command mode, / search mode, q quit",
		"  Command  type a command, Enter runs it, ESC cancels",
		"  Search   type a keyword, Enter finds it, ESC cancels",
		"  Error    any key dismisses; : or / enter that mode",
		"",
		"Commands:",
		"  :w <0xaddr> <0xvalue> <0xsize>",
		"       write value (native byte order, max 8 bytes) to disk;",
		"       refused on read-only files",
		"  :b       jump to beginning of file",
		"  :e       jump to end of file",
		"  :0x<addr> go to address (snaps to its row, centered)",
		"",
		"Search:",
		"  /text    ASCII text, case-sensitive",
		"  /0xhex   hex bytes, e.g. /0xe002 matches e0 02",
		"  n/p      cycle matches forward/backward (wraps)",
		"",
		"-f, --frequency <ms>",
		"        external-change refresh period (default 100, min 16); works",
		"        with a file argument or -m memory mode",
		"",
		"Press any key to close this help.",
	}
}
