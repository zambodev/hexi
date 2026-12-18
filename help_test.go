package main

import (
	"bytes"
	"regexp"
	"testing"
)

// Ported from tests/test_help.py — CLI -h/--help pages and the in-app :h popup.
func TestHelp(t *testing.T) {
	setupFixtures(t)

	cliOK := func(name string, args ...string) {
		t.Run(name, func(t *testing.T) {
			stdout, stderr, code := hexiCLI(t, args...)
			ok(t, name, code == 0 && bytes.Contains(stdout, []byte("usage: hexi")) &&
				bytes.Contains(stdout, []byte(":w <0xaddr>")) && !bytes.Contains(stderr, []byte("panic")))
		})
	}

	// CLI: -h/--help anywhere in the args -> page on stdout, exit 0 (no TTY or
	// existing file needed; the scan runs before any file handling)
	for _, flag := range []string{"-h", "--help"} {
		cliOK("cli: "+flag+" alone prints the help page, exits 0", flag)
		cliOK("cli: "+flag+" after a bogus file arg still helps (anywhere)", "/nonexistent/definitely/not/here", flag)
	}

	reHelpBox := regexp.MustCompile(`\+-{3,}\+`)

	// :h opens the popup listing modes and commands inside a bordered box.
	// The harness's trailing ESC closes it again before quit (dump returns), so
	// locate the popup frame in the whole output, not just the last one.
	t.Run("help: :h opens popup with reference content", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte(":h\r")})
		var popup []byte
		for _, f := range bytes.Split(out, []byte(frameSep)) {
			if bytes.Contains(f, []byte("vim-like hex editor")) {
				popup = f
				break
			}
		}
		ok(t, "help: :h opens popup with reference content", st == 0 && popup != nil &&
			bytes.Contains(popup, []byte("Modes:")) && bytes.Contains(popup, []byte(":w <0xaddr>")) &&
			reHelpBox.Match(popup) && errorText(out) == "")
	})

	// any key closes the popup; the dump beneath returns with search intact
	t.Run("help: any key closes popup, dump + highlight intact", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte("/ELF\r"), []byte(":h\r"), []byte("x")})
		ok(t, "help: any key closes popup, dump + highlight intact", st == 0 && topAddr(out) == "00000000" && hasWhite(out))
	})

	// Ctrl-C from the popup quits immediately (exit 0, no trailing q needed)
	t.Run("help: Ctrl-C from popup quits", func(t *testing.T) {
		ok(t, "help: Ctrl-C from popup quits", hexiRunSingle(t, [][]byte{[]byte(":h\r"), []byte("\x03")}) == 0)
	})
}
