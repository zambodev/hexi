package main

// Never use t.Parallel(): setupFixtures() recreates the shared /tmp fixtures between top-level tests.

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
	frameSep          = "\x1b[2J\x1b[H"       // PrintChunk clears the screen before every frame
	defaultQuietGap   = 50 * time.Millisecond // idle gap that ends a drain; fuzz tests lower it
	initialRenderWait = 2 * time.Second
	keyWait           = 500 * time.Millisecond
	startupScanWait   = 3 * time.Second
	singleSettle      = 200 * time.Millisecond
	reapGrace         = 100 * time.Millisecond // flake guard before declaring the child "never exited"
	quitDrainWait     = 300 * time.Millisecond
	signalTailWait    = 1 * time.Second
	reapTimeout       = 3 * time.Second
	cliTimeout        = 5 * time.Second
	waitWatchdog      = 15 * time.Second // safety net: a hung child can't wedge the suite forever
	pollSlice         = 2 * time.Millisecond
	startupQuietGrace = 200 * time.Millisecond // grace before declaring silence final with nothing read yet
)

var (
	windowRows, windowCols = 24, 80 // default pty winsize; runConfig.cols may override per run
)

var (
	repoRoot                string
	binPath                 string // built binary the pty tests spawn (TestMain rebuilds it every run)
	sourceBinary            string // pristine fixture source — read-only, md5-guarded by TestMain
	fixBase, fixSaved       string
	fixSmall, fixGT32       string
	fixEOF, fixEmpty        string
	fixSep, fixWatch, fixRO string

	md5Start   string // MD5 of test_binary.bin as recorded by setupFixtures
	guardStart string // TestMain baseline for the fixture md5 check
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

// TestMain rebuilds ./hexi every run (tested bytes never diverge from sources) and md5-guards the fixture across the whole package run.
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

// Named check result; later checks run even after earlier ones fail.
func ok(t *testing.T, name string, cond bool) {
	t.Helper()
	if !cond {
		t.Errorf("FAIL %s", name)
	}
}

// ------------------------------------------------------------ pty plumbing

// openPtmxPair opens a fresh pty pair; the master is O_NONBLOCK and only ever touched via raw syscalls (see rawRead).
func openPtmxPair() (master, slave *os.File, err error) {
	master, err = os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("open /dev/ptmx: %w", err)
	}
	// TIOCSPTLCK takes an int*: the kernel dereferences it, else EFAULT.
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

type ptySession struct {
	cmd    *exec.Cmd
	master *os.File
	buf    bytes.Buffer
}

func spawnPty(t *testing.T, args []string, setWinsize bool) *ptySession {
	t.Helper()
	master, slave, err := openPtmxPair()
	if err != nil {
		t.Fatalf("pty setup: %v", err)
	}
	cmd := exec.Command(binPath, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// Kernel echo off for the whole session: hexi's MakeRaw captures this state
	// and Restore puts it back on exit — with ECHO left on, key writes sent after
	// the child died (the quit safety nets) would be echoed into buf behind the
	// exit sequences and break trailing-bytes assertions. Termios ioctls on the
	// master fd act on the shared line discipline.
	if tios, err := unix.IoctlGetTermios(int(master.Fd()), unix.TCGETS); err == nil {
		tios.Lflag &^= unix.ECHO
		_ = unix.IoctlSetTermios(int(master.Fd()), unix.TCSETS, tios)
	}
	if setWinsize {
		ws := unix.Winsize{Row: uint16(windowRows), Col: uint16(windowCols)}
		if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &ws); err != nil {
			master.Close()
			slave.Close()
			t.Fatalf("TIOCSWINSZ: %v", err)
		}
	}
	// The window size must be set on the master before cmd.Start().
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

// O_NONBLOCK: Go's runtime poller would swallow non-blocking reads on os.File fds; raw syscalls keep true EAGAIN behavior.
func rawRead(fd int, p []byte) (int, error) {
	for {
		n, err := unix.Read(fd, p)
		if err == syscall.EINTR {
			continue
		}
		return n, err
	}
}

// Errors are returned, not fatal — the caller decides what a dead session means.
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

// drainIn appends output until maxwait elapses in total or the stream stays idle for `quiet`.
func (s *ptySession) drainIn(maxwait, quiet time.Duration) {
	fd := int(s.master.Fd())
	start := time.Now()
	last := start
	scratch := make([]byte, 65536)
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
			return // EIO/EOF/etc — the child is gone
		}
		time.Sleep(pollSlice)
	}
}

func (s *ptySession) drain(maxwait time.Duration) { s.drainIn(maxwait, defaultQuietGap) }

// resizePty changes the pty's winsize and signals the child directly: without a
// controlling tty the kernel drops TIOCSWINSZ's SIGWINCH, so kill makes delivery deterministic.
func resizePty(t *testing.T, s *ptySession, cols, rows int) {
	t.Helper()
	ws := unix.Winsize{Row: uint16(rows), Col: uint16(cols)}
	if err := unix.IoctlSetWinsize(int(s.master.Fd()), unix.TIOCSWINSZ, &ws); err != nil {
		t.Fatalf("TIOCSWINSZ: %v", err)
	}
	if err := s.cmd.Process.Signal(unix.SIGWINCH); err != nil {
		t.Fatalf("SIGWINCH: %v", err)
	}
}

func (s *ptySession) snapshot() []byte {
	b := make([]byte, s.buf.Len())
	copy(b, s.buf.Bytes())
	return b
}

func (s *ptySession) closeMaster() { _ = s.master.Close() }

// waitStatus reaps the child and returns its exit code, or -1 if killed by a signal.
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

// reapWithin waits up to timeout; clean means exit status 0. Stuck children are killed and reaped, leaving no zombie.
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
		<-done // SIGKILL makes Wait return promptly
		return -1, false
	}
}

// quitHexi sends `q` (quits directly in Normal state), drains briefly, closes the master, and reaps.
func (s *ptySession) quitHexi(t *testing.T) int {
	t.Helper()
	_ = s.write([]byte("q"))
	s.drain(quitDrainWait)
	s.closeMaster()
	return s.waitStatus(t)
}

// exitCodeOf maps a cmd.Wait error to an exit code: 0 on clean exit, -1 for signals/anything else non-nil.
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
	path    string        // fixture path; "" means fixBase
	quiet   time.Duration // idle gap ending a drain; 0 means defaultQuietGap (fuzz lowers it)
	cols    int           // terminal width override for this run; 0 keeps the windowCols default
	reverse bool          // pass -r/--reverse-endian to the child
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

// hexiRunCfg is the workhorse behind every runner, driven by runConfig.
func hexiRunCfg(t *testing.T, cfg runConfig, keys [][]byte) (out []byte, st int) {
	t.Helper()
	cfg = cfg.withDefaults()
	if cfg.cols > 0 { // winsize is read synchronously inside spawnPty; restore right after
		savedCols := windowCols
		windowCols = cfg.cols
		defer func() { windowCols = savedCols }()
	}
	args := []string{cfg.path}
	if cfg.reverse {
		args = append([]string{"-r"}, args...)
	}
	s := spawnPty(t, args, true)

	s.drainIn(initialRenderWait, cfg.quiet) // initial render
	for _, k := range keys {
		if s.write(k) != nil {
			break // session died mid-keys; still run the quit sequence below
		}
		s.drainIn(keyWait, cfg.quiet)
	}
	// ESC returns to Normal from any mode (and dismisses errors); then q quits.
	// The second q is a safety net in case the app was still in ErrorState.
	for _, k := range [][]byte{{0x1b}, []byte("q"), []byte("q")} {
		if s.write(k) != nil {
			break
		}
		s.drainIn(keyWait, cfg.quiet)
	}
	s.closeMaster()
	return s.snapshot(), s.waitStatus(t)
}

// hexiRun: base fixture, default window/quiet.
func hexiRun(t *testing.T, keys [][]byte) ([]byte, int) {
	return hexiRunCfg(t, runConfig{}, keys)
}

// hexiRunOn: same, on a specific fixture path.
func hexiRunOn(t *testing.T, path string, keys [][]byte) ([]byte, int) {
	return hexiRunCfg(t, runConfig{path: path}, keys)
}

// hexiRunStartup: no window size set; reads until the first idle gap or EOF within startupScanWait. For startup-failure tests; returns (output, status).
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
			break // first idle tick after output — or a long silence up front
		}
		_ = err // EAGAIN while waiting for the app to say anything; loop handles it via pollSlice below
		time.Sleep(pollSlice)
	}
	s.closeMaster()
	return s.snapshot(), s.waitStatus(t)
}

// hexiRunSingle: sends ONLY keys, then waits for the app to exit on its own (no trailing ESC/q safety net). Returns -1 if it never exits (it gets SIGKILLed).
func hexiRunSingle(t *testing.T, keys [][]byte) int {
	t.Helper()
	s := spawnPty(t, []string{fixBase}, true)
	time.Sleep(singleSettle)                  // let startup defers settle
	s.drainIn(2*time.Second, defaultQuietGap) // initial frame (result discarded)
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

// hexiCLI runs hexi as a plain subprocess — pipes, no pty; 5s timeout.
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
		code = exitCodeOf(err) // -1 if the ctx timeout killed it → checks fail loudly
	} else {
		code = 0
	}
	return so.Bytes(), se.Bytes(), code
}

// expectError: runs a command that must end in the red `! want` error and exit 0.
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
	// (?m): frames now open with the header row, so an address matches at any line start — first hit is still the topmost data row.
	// optional \x1b[7m prefix after the anchor: the :0x flash row opens reverse
	// video at line start — still exactly one match per data row
	reTopAddr   = regexp.MustCompile("(?m)^(?:\\x1b\\[7m)?([0-9a-f]{8})    ")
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

// topAddr returns the address rendered on the first data row (below the header) of the last frame, or "".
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

// findErrors returns every red `! …` command-bar error in the whole output. The trailing q dismisses a pending error, so error text may exist only in earlier frames — always search the entire output.
func findErrors(out []byte) []string {
	ms := reFindError.FindAllSubmatchIndex(out, -1)
	res := make([]string, 0, len(ms))
	for _, m := range ms {
		res = append(res, string(out[m[2]:m[3]]))
	}
	return res
}

// errorText is the last error shown anywhere in the output, or "".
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

// setupFixtures recreates every fixture fresh. Safe to call at the start of each top-level test because tests run sequentially (never t.Parallel()).
func setupFixtures(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(sourceBinary); err != nil {
		t.Fatalf("testdata/test_binary.bin not found: %v", err)
	}
	md5Start = md5File(sourceBinary)

	copyFile(sourceBinary, fixBase)  // base every test runs against (same bytes everywhere)
	copyFile(sourceBinary, fixSaved) // scratch copy for direct-write (no-save) tests
	copyFile(sourceBinary, fixWatch) // scratch copy for external-write watcher tests

	// 40-byte edge-case file (clamp/bounds tests)
	if err := os.WriteFile(fixSmall, rangeBytes(40), 0o644); err != nil {
		t.Fatal(err)
	}
	// exactly 2 full rows (size%16==0): the final row's start is 0x10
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
	_ = os.Chmod(fixRO, 0o444) // best effort; writeDenied() below is the real gate
}
