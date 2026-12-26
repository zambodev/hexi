package main

import (
	"bytes"
	"fmt"
	"testing"
	"time"
)

// Arg validation runs before file/TTY//dev/mem handling — plain CLI runs suffice.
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
	cliErr("cli: -f abc -> invalid frequency", []string{"-f", "abc", fixSmall}, []byte("invalid frequency"))
	cliErr("cli: --frequency=x -> invalid frequency (= form)", []string{"--frequency=x", fixSmall}, []byte("invalid frequency"))
	cliErr("cli: -f 0 -> below minimum", []string{"-f", "0", fixSmall}, []byte("frequency must be >= "))
	cliErr("cli: -f 15 -> below minimum", []string{"-f", "15", fixSmall}, []byte("frequency must be >= "))
	cliErr("cli: dangling -f -> missing value for -f", []string{"-f"}, []byte("missing value for -f"))

	// parseFrequency directly: the accepted edge and unit conversion
	t.Run("parse frequency values", func(t *testing.T) {
		d, err := parseFrequency(fmt.Sprint(minWatchFreqMs))
		ok(t, "cli: minimum frequency accepted as-is", err == nil && d == minWatchFreqMs*time.Millisecond)
		d, err = parseFrequency("250")
		ok(t, "cli: 250 -> 250ms", err == nil && d == 250*time.Millisecond)
		for _, bad := range []string{"", "-1", "abc", fmt.Sprint(minWatchFreqMs - 1)} {
			if _, err := parseFrequency(bad); err == nil {
				t.Errorf("parseFrequency(%q): want error", bad)
			}
		}
	})

	// help page documents the memory-mode flags and the readout toggle
	t.Run("cli: --help lists -m/-s memory mode", func(t *testing.T) {
		stdout, stderr, code := hexiCLI(t, "--help")
		ok(t, "cli: --help lists -m/-s memory mode",
			code == 0 && bytes.Contains(stdout, []byte("-m <0xaddr> -s <size>")) &&
				bytes.Contains(stdout, []byte("/dev/mem")) && !bytes.Contains(stderr, []byte("panic")))
	})
	t.Run("cli: --help lists -r reverse-endian", func(t *testing.T) {
		stdout, _, code := hexiCLI(t, "--help")
		ok(t, "cli: --help lists -r reverse-endian",
			code == 0 && bytes.Contains(stdout, []byte("-r, --reverse-endian")))
	})
	t.Run("cli: --help lists -f frequency", func(t *testing.T) {
		stdout, _, code := hexiCLI(t, "--help")
		ok(t, "cli: --help lists -f frequency",
			code == 0 && bytes.Contains(stdout, []byte("-f, --frequency <ms>")))
	})

	// -r is a boolean flag before the file arg: if it were parsed as the
	// positional instead, the error would be "no such file", not the TTY check.
	t.Run("cli: -r consumes no value and keeps the next arg as the file", func(t *testing.T) {
		_, stderr, code := hexiCLI(t, "-r", fixSmall) // pipes: stops at the terminal check
		ok(t, "cli: -r parses cleanly (fails later on missing TTY)",
			code == 1 && bytes.Contains(stderr, []byte("stdin is not a terminal")) && !bytes.Contains(stderr, []byte("panic")))
	})
}
