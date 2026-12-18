package main

import (
	"bytes"
	"testing"
)

// Ported from tests/test_cli_flags.py — -m/--memory and -s/--size memory-mode
// arg validation runs before any file/TTY//dev/mem handling, so every misuse is
// testable without root. Plain subprocesses: no pty involved.
func TestCLIFlags(t *testing.T) {
	setupFixtures(t)

	cliErr := func(name string, args []string, needle []byte) {
		t.Run(name, func(t *testing.T) {
			_, stderr, code := hexiCLI(t, args...)
			ok(t, name, code == 1 && bytes.Contains(stderr, needle) && !bytes.Contains(stderr, []byte("panic")))
		})
	}

	cliErr("cli: -m without -s -> usage", []string{"-m", "0x1000"}, []byte("usage")) // -s required
	cliErr("cli: --memory=0x1000 without -s -> usage (= form, same rule)", []string{"--memory=0x1000"}, []byte("usage"))
	cliErr("cli: -s without -m -> -s requires -m", []string{"-s", "0x10"}, []byte("-s requires -m")) // -m required
	cliErr("cli: --size=0x10 without -m -> -s requires -m (= form)", []string{"--size=0x10"}, []byte("-s requires -m"))
	cliErr("cli: file arg + -m cannot combine", []string{"-m", "0x1000", "-s", "0x10", fixSmall}, []byte("cannot combine"))
	cliErr("cli: dangling -m -> missing value for -m", []string{"-m"}, []byte("missing value for -m"))
	cliErr("cli: -m xyz -> requires 0x prefix", []string{"-m", "xyz", "-s", "0x10"}, []byte("requires 0x prefix"))
	cliErr("cli: --memory=abc -> address requires 0x prefix (= form)", []string{"--memory=abc", "--size=0x10"}, []byte("address requires 0x prefix"))
	cliErr("cli: -s abc -> size requires 0x prefix", []string{"-m", "0x1000", "-s", "abc"}, []byte("size requires 0x prefix"))
	cliErr("cli: -s 0x0 -> size must be positive", []string{"-m", "0x1000", "-s", "0x0"}, []byte("size must be positive"))
	cliErr("cli: -m 0x-1 -> non-negative", []string{"-m", "0x-1", "-s", "0x10"}, []byte("non-negative"))

	// help page now documents the memory-mode flags
	t.Run("cli: --help lists -m/-s memory mode", func(t *testing.T) {
		stdout, stderr, code := hexiCLI(t, "--help")
		ok(t, "cli: --help lists -m/-s memory mode",
			code == 0 && bytes.Contains(stdout, []byte("-m <0xaddr> -s <size>")) &&
				bytes.Contains(stdout, []byte("/dev/mem")) && !bytes.Contains(stderr, []byte("panic")))
	})
}
