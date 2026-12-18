package main

// Black-box pty test harness, ported from tests/harness.py (Python suite being
// retired). Spawns the built ./hexi on a fresh /dev/ptmx with the slave as its
// stdio, drives it with raw key bytes, and asserts against rendered frames and
// exit status — same coverage model as the Python tests.
//
// Rules for every test in this package that uses the harness:
//   - NEVER call t.Parallel(): fixtures under /tmp are shared and recreated by
//     setupFixtures() at the start of each top-level test (mirrors the Python
//     per-file setup_fixtures()), so tests must run single-threaded sequentially.
//   - Call setupFixtures(t) at the top of every top-level test that needs a
//     fixture, exactly like the old Python files did.
//
// Harness parity notes vs. the Python original:
//   - Window size is set on the master BEFORE exec. The Python harness had to
//     do it after pty.fork() because its master fd only existed post-fork (the
//     "0x0 rows" quirk); setting winsize up-front here keeps that guarantee and
//     removes the spawn race entirely.
//   - No controlling tty is set for the child (Python's pty.fork does login_tty-
//     style setup). Verified safe: hexi never opens /dev/tty, uses no job-control
//     signals, and TIOCSWINSZ/MakeRaw ioctls don't need ctty.
//   - exit-status convention matches Python: process exit code, or -1 if it died
//     from a signal (harness "killed/stuck" paths also report -1; every check in
//     the old suites only ever compares against 0 or non-zero).
//   - Drain timing constants mirror harness.py; see the *Wait/*Gap consts below.

import (
	"bytes"
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const (
	frameSep          = "\x1b[2J\x1b[H"        // PrintChunk clears the screen before every frame
	defaultQuietGap   = 50 * time.Millisecond  // Python harness `quiet` default (fuzz overrides lower)
	initialRenderWait = 2 * time.Second        // run(): max wait for the first frame
	keyWait           = 500 * time.Millisecond // run(): per-key drain cap
	startupScanWait   = 3 * time.Second        // run_startup(): total read budget
	singleSettle      = 200 * time.Millisecond // run_single(): settle sleeps (parity)
	reapGrace         = 100 * time.Millisecond // extra grace before declaring "never exited" (flake guard vs bare WNOHANG)
	quitDrainWait     = 300 * time.Millisecond // quit_hexi() tail drain
	signalTailWait    = 1 * time.Second        // signals: post-kill clean-exit drain cap
	reapTimeout       = 3 * time.Second        // signals: reap deadline before SIGKILL
	cliTimeout        = 5 * time.Second        // subprocess.run(timeout=5) parity
	waitWatchdog      = 15 * time.Second       // Go-only safety net: Python's waitpid could block forever; ours can't
	pollSlice         = 2 * time.Millisecond   // idle-poll granularity for O_NONBLOCK master reads
	startupQuietGrace = 200 * time.Millisecond // run_startup(): grace before declaring silence final with zero output yet

	windowRows, windowCols = 24, 80 // every suite uses the default (24, 80) terminal
)

var (
	repoRoot                string
	binPath                 string // built binary the pty tests spawn (TestMain rebuilds it every run)
	sourceBinary            string // pristine fixture source — read-only, md5-guarded by TestMain
	fixBase, fixSaved       string
	fixSmall, fixGT32       string
	fixEOF, fixEmpty        string
	fixSep, fixWatch, fixRO string

	md5Start   string // MD5 of test_binary.bin as of the latest setupFixtures (features parity: harness.MD5_START)
	guardStart string // TestMain baseline for the run_all.sh-style integrity guard
)

func init() {
	// Anchor paths to this file's directory so `go test` works regardless of cwd.
	_, thisFile, _, _ := runtime.Caller(0)
	repoRoot = filepath.Dir(thisFile)
	binPath = filepath.Join(repoRoot, "hexi")
	sourceBinary = filepath.Join(repoRoot, "testdata", "test_binary.bin")
	tmp := os.TempDir()
	fixBase = filepath.Join(tmp, "hexi_suite_base.bin")
	fixSaved = filepath.Join(tmp, "hexi_suite_saved.bin")
	fixSmall = filepath.Join(tmp, "hexi_suite_small.bin")
	fixGT32 = filepath.Join(tmp, "hexi_suite_gt32.bin")
	fixEOF = filepath.Join(tmp, "hexi_suite_eof.bin")
	fixEmpty = filepath.Join(tmp, "hexi_suite_empty.bin")
	fixSep = filepath.Join(tmp, "hexi_suite_sep.bin")
	fixWatch = filepath.Join(tmp, "hexi_suite_watch.bin")
	fixRO = filepath.Join(tmp, "hexi_suite_ro.bin")
}

// TestMain rebuilds ./hexi unconditionally (decided 2026-12-18: tested bytes can
// never diverge from sources), then enforces the run_all.sh md5 guard on
// test_binary.bin across the whole package run.
func TestMain(m *testing.M) {
	build := exec.Command("go", "build", "-o", binPath, ".")
	build.Dir = repoRoot
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "hexi pty harness: go build failed: %v\n%s\n", err, out)
		os.Exit(1)
	}
	if _, err := os.Stat(sourceBinary); err != nil {
		fmt.Fprintln(os.Stderr, "hexi pty harness: testdata/test_binary.bin not found")
		os.Exit(1)
	}
	guardStart = md5File(sourceBinary)
	code := m.Run()
	if cur := md5File(sourceBinary); cur != guardStart {
		fmt.Fprintln(os.Stderr, "FAIL: test_binary.bin changed during the test run — restore it")
		code = 1
	}
	os.Exit(code)
}

// ok records one named check result, mirroring harness.check(): every check in a
// suite runs even after earlier ones fail, and failures are reported by name.
func ok(t *testing.T, name string, cond bool) {
	t.Helper()
	if !cond {
		t.Errorf("FAIL %s", name)
	}
}

// ------------------------------------------------------------ pty plumbing

// openPtmxPair opens a fresh pseudo-terminal pair using only x/sys/unix ioctls
// (no creack/pty dependency — the project keeps third-party deps minimal by
// choice), mirroring Python's os.openpty(). The master is opened O_NONBLOCK and
// all data movement on it uses raw unix.Read/unix.Write (see rawRead): Go's
// runtime poller would otherwise swallow the non-blocking semantics and an idle
// pty read would block forever. TIOCSPTLCK needs the pointer-taking variant —
// the kernel dereferences its argument, so a plain value yields EFAULT.
func openPtmxPair() (master, slave *os.File, err error) {
	master, err = os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("open /dev/ptmx: %w", err)
	}
	// TIOCSPTLCK takes an int* (the kernel dereferences the argument), so it needs
	// the pointer variant — passing a plain value yields EFAULT ("bad address").
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		master.Close()
		return nil, nil, fmt.Errorf("TIOCSPTLCK: %w", err)
	}
	n, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		master.Close()
		return nil, nil, fmt.Errorf("TIOCGPTN: %w", err)
	}
	slave, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		return nil, nil, fmt.Errorf("open /dev/pts/%d: %w", n, err)
	}
	return master, slave, nil
}

// ptySession is one live hexi process on its own pty. buf accumulates every
// drained byte (parity with the Python harness's shared `out` bytearray).
type ptySession struct {
	cmd    *exec.Cmd
	master *os.File
	buf    bytes.Buffer
}

// spawnPty starts hexi <args...> on a fresh ptmx. setWinsize=false replicates
// run_startup()'s no-window-size behavior; everything else uses (24, 80).
func spawnPty(t *testing.T, args []string, setWinsize bool) *ptySession {
	t.Helper()
	master, slave, err := openPtmxPair()
	if err != nil {
		t.Fatalf("pty setup: %v", err)
	}
	cmd := exec.Command(binPath, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if setWinsize {
		ws := unix.Winsize{Row: windowRows, Col: windowCols}
		if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &ws); err != nil {
			master.Close()
			slave.Close()
			t.Fatalf("TIOCSWINSZ: %v", err)
		}
	}
	if err := cmd.Start(); err != nil {
		master.Close()
		slave.Close()
		t.Fatalf("start hexi: %v", err)
	}
	// The parent must not keep the slave side open, or master reads never see EOF.
	slave.Close()
	return &ptySession{cmd: cmd, master: master}
}

func (s *ptySession) pid() int { return s.cmd.Process.Pid }

// rawRead/rawWrite move bytes via direct syscalls on the master fd, NOT os.File
// methods. Reason: modern Go runtimes register OpenFile'd fds with the network
// poller and serve Reads/Writes from it in deadline semantics — an idle pty then
// blocks forever regardless of the kernel's O_NONBLOCK (verified empirically).
// Raw syscalls keep true EAGAIN behavior, which is what the drain loops rely on.
func rawRead(fd int, p []byte) (int, error) {
	for {
		n, err := unix.Read(fd, p)
		if err == syscall.EINTR {
			continue
		}
		return n, err
	}
}

// write sends raw bytes to the pty master. Errors are returned, not fatal —
// callers mirror Python's try/except-break-on-write-failure behavior.
func (s *ptySession) write(p []byte) error {
	fd := int(s.master.Fd())
	for len(p) > 0 {
		n, err := unix.Write(fd, p)
		if n > 0 {
			p = p[n:]
		}
		if err != nil {
			if err == syscall.EINTR && len(p) > 0 {
				continue // signal interrupted the write; keep what's left
			}
			return err
		}
	}
	return nil
}

// drainIn appends output until maxwait elapses in total or the stream goes idle
// for `quiet` (Python harness drain semantics: select() with a short window, but
// O_NONBLOCK + EAGAIN polling achieves the same). Any read error other than
// EAGAIN (e.g. EIO once the child exits) ends the session — parity with Python's
// OSError-break on a dead master.
func (s *ptySession) drainIn(maxwait, quiet time.Duration) {
	fd := int(s.master.Fd())
	start := time.Now()
	last := start
	scratch := make([]byte, 65536) // parity: os.read(fd, 65536)
	for {
		n, err := rawRead(fd, scratch)
		if n > 0 {
			s.buf.Write(scratch[:n])
			last = time.Now()
			continue
		}
		now := time.Now()
		if now.Sub(start) >= maxwait || now.Sub(last) > quiet {
			return
		}
		if err != nil && !errors.Is(err, syscall.EAGAIN) {
			return // EIO/EOF/etc — the child is gone; stop reading like Python does
		}
		time.Sleep(pollSlice)
	}
}

func (s *ptySession) drain(maxwait time.Duration) { s.drainIn(maxwait, defaultQuietGap) }

// snapshot copies everything drained so far (parity: bytes(out)).
func (s *ptySession) snapshot() []byte {
	b := make([]byte, s.buf.Len())
	copy(b, s.buf.Bytes())
	return b
}

func (s *ptySession) closeMaster() { _ = s.master.Close() }

// waitStatus reaps the child like Python's os.waitpid + WEXITSTATUS: exit code,
// or -1 if killed by a signal. watchWaitdog caps the wait (Python could block
// forever here; a hung test suite is worse than a loud failure).
func (s *ptySession) waitStatus(t *testing.T) int {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- s.cmd.Wait() }()
	select {
	case err := <-done:
		return exitCodeOf(err)
	case <-time.After(waitWatchdog):
		_ = s.cmd.Process.Kill()
		t.Errorf("hexi (pid %d) did not exit within %s — killed", s.pid(), waitWatchdog)
		<-done
		return -1
	}
}

// reapWithin waits up to timeout for the child to finish; clean reports exactly
// Python's exited_cleanly(): ran to completion AND exit code 0. A stuck child is
// SIGKILLed and reaped (no zombie left behind for later tests).
func (s *ptySession) reapWithin(timeout time.Duration) (code int, clean bool) {
	done := make(chan error, 1)
	go func() { done <- s.cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			return 0, true
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			if ws, ok := ee.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Exited() {
				return ws.ExitStatus(), ws.ExitStatus() == 0
			}
		}
		return -1, false // signaled or unknown — not a clean exit either way
	case <-time.After(timeout):
		_ = s.cmd.Process.Kill()
		<-done // bounded in practice: SIGKILL makes Wait return promptly
		return -1, false
	}
}

// quitHexi sends `q` (quits directly in Normal state), drains briefly, closes the
// master, and reaps — parity with harness.quit_hexi().
func (s *ptySession) quitHexi(t *testing.T) int {
	t.Helper()
	_ = s.write([]byte("q"))
	s.drain(quitDrainWait)
	s.closeMaster()
	return s.waitStatus(t)
}

// exitCodeOf maps a cmd.Wait error to the Python status convention: 0 on clean
// exit, -1 for signals/anything else non-nil.
func exitCodeOf(waitErr error) int {
	if waitErr == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(waitErr, &ee) {
		if ws, ok := ee.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Exited() {
			return ws.ExitStatus()
		}
	}
	return -1
}

// ------------------------------------------------------------- test runners

type runConfig struct {
	path  string        // fixture path; "" means fixBase
	quiet time.Duration // idle gap ending a drain; 0 means defaultQuietGap (fuzz lowers it)
}

func (c runConfig) withDefaults() runConfig {
	if c.path == "" {
		c.path = fixBase
	}
	if c.quiet == 0 {
		c.quiet = defaultQuietGap
	}
	return c
}

// hexiRunCfg is the workhorse behind every runner; Python's run(keys, path=...,
// quiet=...) maps to it via runConfig.
func hexiRunCfg(t *testing.T, cfg runConfig, keys [][]byte) (out []byte, st int) {
	t.Helper()
	cfg = cfg.withDefaults()
	s := spawnPty(t, []string{cfg.path}, true)

	s.drainIn(initialRenderWait, cfg.quiet) // initial render
	for _, k := range keys {
		if s.write(k) != nil {
			break // session died mid-keys; still run the quit sequence below (parity)
		}
		s.drainIn(keyWait, cfg.quiet)
	}
	// ESC returns to Normal from any mode (and dismisses errors; ignored in
	// Normal); then q quits. The second q is a safety net in case the app was in
	// ErrorState when the first q arrived. (Parity comment from harness.py.)
	for _, k := range [][]byte{{0x1b}, []byte("q"), []byte("q")} {
		if s.write(k) != nil {
			break
		}
		s.drainIn(keyWait, cfg.quiet)
	}
	s.closeMaster()
	return s.snapshot(), s.waitStatus(t)
}

// hexiRun: Python run(keys) — base fixture, default window/quiet.
func hexiRun(t *testing.T, keys [][]byte) ([]byte, int) {
	return hexiRunCfg(t, runConfig{}, keys)
}

// hexiRunOn: Python run(keys, path=...) on a specific fixture.
func hexiRunOn(t *testing.T, path string, keys [][]byte) ([]byte, int) {
	return hexiRunCfg(t, runConfig{path: path}, keys)
}

// hexiRunStartup: Python run_startup(path) — no window size set (parity), read
// until the first idle gap or EOF within startupScanWait; for startup-failure
// tests. Returns (output, status).
func hexiRunStartup(t *testing.T, path string) ([]byte, int) {
	t.Helper()
	s := spawnPty(t, []string{path}, false)
	fd := int(s.master.Fd())
	start := time.Now()
	got := false // saw at least one read (data or session-end error)
	scratch := make([]byte, 65536)
	for time.Since(start) < startupScanWait {
		n, err := rawRead(fd, scratch)
		if n > 0 {
			s.buf.Write(scratch[:n])
			got = true
			continue
		}
		if got || time.Since(start) >= startupQuietGrace {
			break // first idle tick after output — or a long silence up front (parity: Python breaks on its select timeout)
		}
		_ = err // EAGAIN while waiting for the app to say anything; loop handles it via pollSlice below
		time.Sleep(pollSlice)
	}
	s.closeMaster()
	return s.snapshot(), s.waitStatus(t)
}

// hexiRunSingle: Python run_single(keys) on the base fixture — sends ONLY keys,
// then waits for the app to exit on its own (no trailing ESC/q safety net).
// Returns -1 if the app never exited (it gets SIGKILLed, like the Python None).
func hexiRunSingle(t *testing.T, keys [][]byte) int {
	t.Helper()
	s := spawnPty(t, []string{fixBase}, true)
	time.Sleep(singleSettle)                  // let startup defers settle
	s.drainIn(2*time.Second, defaultQuietGap) // initial frame (result discarded; parity)
	for _, k := range keys {
		if s.write(k) != nil {
			break
		}
		time.Sleep(singleSettle)
	}
	s.drainIn(2*time.Second, defaultQuietGap) // exit-time output (discarded; also gives the child time to die)
	s.closeMaster()

	done := make(chan error, 1)
	go func() { done <- s.cmd.Wait() }()
	select {
	case err := <-done:
		return exitCodeOf(err)
	case <-time.After(reapGrace): // WNOHANG-equivalent with a small flake guard
		_ = s.cmd.Process.Kill()
		<-done
		return -1
	}
}

// hexiCLI runs hexi as a plain subprocess — pipes, NO pty (parity with the
// Python suites' subprocess.run calls for CLI validation/help paths, which run
// before any file/TTY handling). 5s timeout like Python's timeout=5.
func hexiCLI(t *testing.T, args ...string) (stdout, stderr []byte, code int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), cliTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, args...)
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("hexi %v failed to run: %v", args, err) // timeout/startup failure, not an exit code
		}
		code = exitCodeOf(err) // -1 if the ctx timeout killed it → checks fail loudly, as Python's TimeoutExpired did
	} else {
		code = 0
	}
	return so.Bytes(), se.Bytes(), code
}

// expectError: Python harness.expect_error(name, keys, expected, path=...) —
// runs a command that must end in the red `! expected` error and exit 0.
func expectError(t *testing.T, name string, cfg runConfig, keys [][]byte, want string) {
	t.Helper()
	out, st := hexiRunCfg(t, cfg, keys)
	got := errorText(out)
	if got != want || st != 0 {
		t.Errorf("FAIL %s\n    expected: %q with status 0\n    got:      %q with status %d", name, want, got, st)
	}
}

// --------------------------------------------------------- frame assertions

var (
	reTopAddr   = regexp.MustCompile(`^([0-9a-f]{8})    `)
	reFindError = regexp.MustCompile("\x1b\\[31m! (.*?)\x1b\\[39m")
)

// lastFrame returns the content after the final clear-screen sequence.
func lastFrame(out []byte) []byte {
	i := bytes.LastIndex(out, []byte(frameSep))
	if i < 0 {
		return out
	}
	return out[i+len(frameSep):]
}

func frameCount(out []byte) int { return bytes.Count(out, []byte(frameSep)) }

// topAddr returns the address rendered on the first row of the last frame, or ""
// (Python: None; all old checks compare against literal addresses).
func topAddr(out []byte) string {
	m := reTopAddr.FindSubmatch(lastFrame(out))
	if m == nil {
		return ""
	}
	return string(m[1])
}

// rowBytes returns the rendered slice for an address (hex pane + ASCII up to the
// next \r), searched across whatever scope is passed — full output or a frame.
func rowBytes(scope []byte, addrHex string) ([]byte, bool) {
	re := regexp.MustCompile(regexp.QuoteMeta(addrHex) + `    (.*?)\r`)
	m := re.FindSubmatch(scope)
	if m == nil {
		return nil, false
	}
	return m[1], true
}

// findErrors returns every red `! …` command-bar error in the whole output. The
// harness's trailing q dismisses a pending error, so error text may only exist in
// earlier frames — always search the entire output (parity comment from harness.py).
func findErrors(out []byte) []string {
	ms := reFindError.FindAllSubmatchIndex(out, -1)
	res := make([]string, 0, len(ms))
	for _, m := range ms {
		res = append(res, string(out[m[2]:m[3]]))
	}
	return res
}

// errorText is the last error shown anywhere in the output, or "" (Python None).
func errorText(out []byte) string {
	es := findErrors(out)
	if len(es) == 0 {
		return ""
	}
	return es[len(es)-1]
}

func errorInLastFrame(out []byte) bool {
	return reFindError.Match(lastFrame(out))
}

func hasRedBg(out []byte) bool  { return bytes.Contains(lastFrame(out), []byte("\x1b[41m")) }
func hasYellow(out []byte) bool { return bytes.Contains(lastFrame(out), []byte("\x1b[33m")) }
func hasWhite(out []byte) bool  { return bytes.Contains(lastFrame(out), []byte("\x1b[47m")) }

// ------------------------------------------------------------ fixtures/md5

func md5File(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := md5.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func copyFile(src, dst string) {
	in, err := os.Open(src)
	if err != nil {
		panic(err)
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		panic(err)
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		panic(err)
	}
}

func rangeBytes(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i)
	}
	return b
}

// setupFixtures recreates every fixture fresh — exact parity with Python's
// per-file setup_fixtures(). Safe to call at the start of each top-level test
// because tests run sequentially (never t.Parallel()).
func setupFixtures(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(sourceBinary); err != nil {
		t.Fatalf("testdata/test_binary.bin not found: %v", err)
	}
	md5Start = md5File(sourceBinary) // features parity: harness.MD5_START

	copyFile(sourceBinary, fixBase)  // base every test runs against (same bytes everywhere)
	copyFile(sourceBinary, fixSaved) // scratch copy for direct-write (no-save) tests
	copyFile(sourceBinary, fixWatch) // scratch copy for external-write watcher tests

	// 40-byte edge-case file (clamp/bounds tests)
	if err := os.WriteFile(fixSmall, rangeBytes(40), 0o644); err != nil {
		t.Fatal(err)
	}
	// exactly 2 full rows (size%16==0): the final row's start (0x10) is above the
	// old maxOffset=len-17 bound and used to be rejected by :0x goto
	if err := os.WriteFile(fixGT32, rangeBytes(32), 0o644); err != nil {
		t.Fatal(err)
	}
	// 1000 bytes with a unique marker at 900 (~6 rows before EOF); in a 24-row
	// window a top-aligned jump to it would leave the screen half blank
	if err := os.WriteFile(fixEOF, append(append(bytes.Repeat([]byte("A"), 900), []byte("ZZEOFMARK")...), bytes.Repeat([]byte("B"), 91)...), 0o644); err != nil {
		t.Fatal(err)
	}
	// zero-size file: no mmap, empty view
	if f, err := os.Create(fixEmpty); err != nil {
		t.Fatal(err)
	} else {
		f.Close()
	}
	// 16 bytes with 0x22 at idx 4 and 8 — both land on hex-pane group separators
	// (idx%4==0), exposing separator-highlight bleed
	sep := make([]byte, 16)
	sep[4], sep[8] = 0x22, 0x22
	if err := os.WriteFile(fixSep, sep, 0o644); err != nil {
		t.Fatal(err)
	}
	// read-only fixture for :w denial tests: restore perms if a previous run left
	// it behind (a 0444 file can't be rewritten), then strip write bits. Tests
	// relying on denied writes probe first — as root the permission bits don't
	// bind and they skip (see test_readonly.go).
	if _, err := os.Stat(fixRO); err == nil {
		_ = os.Chmod(fixRO, 0o644)
		_ = os.Remove(fixRO)
	}
	if err := os.WriteFile(fixRO, rangeBytes(64), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(fixRO, 0o444) // best effort, like the Python harness
}
