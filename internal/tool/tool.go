// Package tool implements the ovid commands. Every command writes JSON lines
// to stdout; the last line is the result and always has "ok".
package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"ovid/internal/check"
	"ovid/internal/compile"
	"ovid/internal/hostfs"
	"ovid/internal/ir"
	"ovid/internal/module"
	"ovid/internal/verify"
)

// Exit codes.
const (
	ExitOK    = 0
	ExitFail  = 1  // the program has errors, or the request failed
	ExitStale = 2  // an edit named a hash or revision that has moved on
	ExitUsage = 64 // bad command line
	ExitBuild = 125
)

// maxErrors caps error lines; the summary still counts all of them.
const maxErrors = 40

func emit(w io.Writer, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	w.Write(buf.Bytes())
}

func fail(w io.Writer, code, msg, hint string) int {
	r := map[string]any{"ok": false, "error": code, "message": msg}
	if hint != "" {
		r["hint"] = hint
	}
	emit(w, r)
	return ExitFail
}

// checked is a loaded module with its check result.
type checked struct {
	m     *module.Module
	res   *check.Result
	diags []module.Diag
}

type writeGuard struct {
	ctx     context.Context
	stop    context.CancelFunc
	release func() error
}

// Only the writer releases the marker, after all file operations have
// returned. The signal handler merely requests cancellation.
func (g *writeGuard) finish(w io.Writer, exit *int) {
	if g.release == nil {
		return
	}
	defer g.stop()
	if err := g.release(); err != nil {
		*exit = fail(w, "lock_cleanup", err.Error(), "changes may already be committed. Do not replay the command. Check for active writers on all hosts before removing a stale marker, then reread the module and replan")
	}
}

// lockModule takes the module's write lock (see module.LockWait), waiting
// at most module.LockTimeout. While it waits it writes one "waiting" fact,
// so a command blocked by another writer does not look hung. If the lock
// cannot be had it reports why and returns a nil guard and the exit code.
func lockModule(dir string, dryRun bool, w io.Writer) (*writeGuard, int) {
	if dryRun {
		return &writeGuard{ctx: context.Background()}, ExitOK
	}
	if dir == "" {
		dir = "."
	}
	timeout, err := module.LockTimeout()
	if err != nil {
		fail(w, "usage", err.Error(), "unset it to wait the default "+module.DefaultLockTimeout.String())
		return nil, ExitUsage
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	unlock, err := module.LockWaitContext(ctx, dir, timeout, func(path string) {
		emit(w, map[string]any{"fact": "waiting", "for": "lock", "file": path, "timeout_ms": timeout.Milliseconds(),
			"message": "another ovid command is writing this module; waiting up to " + timeout.String() + " for its lock"})
	})
	if err == nil {
		return &writeGuard{ctx: ctx, stop: stop, release: unlock}, ExitOK
	}
	stop()
	var te *module.LockTimeoutError
	switch {
	case errors.Is(err, context.Canceled):
		return nil, fail(w, "canceled", err.Error(), "")
	case errors.Is(err, module.ErrLockUnsupported):
		return nil, fail(w, "unsupported_host", err.Error(), "")
	case errors.As(err, &te):
		emit(w, map[string]any{"ok": false, "error": "lock_timeout", "message": te.Error() + "; nothing was written",
			"file": te.Path, "waited_ms": te.Waited.Milliseconds(),
			"hint": "retry or check for writers on all hosts before removing a stale .ovid-write.lock. " +
				module.LockTimeoutEnv + "=30s waits longer"})
		return nil, ExitFail
	default:
		return nil, fail(w, "load", err.Error(), "")
	}
}

func loadForWrite(ctx context.Context, dir string, overlay map[string][]byte, w io.Writer) (*module.Module, int) {
	if dir == "" {
		dir = "."
	}
	m, err := module.LoadOverlayContext(ctx, dir, overlay)
	if ctx.Err() != nil {
		return nil, fail(w, "canceled", ctx.Err().Error(), "")
	}
	if err != nil {
		return nil, fail(w, "load", err.Error(), "")
	}
	return m, ExitOK
}

func load(dir string) (*module.Module, error) {
	if dir == "" {
		dir = "."
	}
	return module.Load(dir)
}

// loadBuild is load without _test.ov files.
func loadBuild(dir string) (*module.Module, error) {
	if dir == "" {
		dir = "."
	}
	return module.LoadBuild(dir)
}

func runCheck(m *module.Module) *checked {
	c := &checked{m: m}
	c.diags = append(c.diags, m.Errors...)
	if len(m.Errors) > 0 {
		// Do not typecheck a tree with holes; every error would cascade.
		c.res = &check.Result{Types: map[string]string{}}
		return c
	}
	c.res = check.Errors(m.Prog)
	for _, is := range c.res.Issues {
		d := module.Diag{Fact: "error", Code: is.Code, Message: is.Message, ID: is.ID,
			Expected: is.Expected, Got: is.Got, Hint: is.Hint}
		if is.At != nil {
			var a, b module.Pos
			d.File, a, b, d.Source = m.Where(*is.At)
			d.Line, d.Col, d.EndLine, d.EndCol = a.Line, a.Col, b.Line, b.Col
		} else {
			m.Locate(&d)
		}
		c.diags = append(c.diags, d)
	}
	return c
}

func (c *checked) writeDiags(w io.Writer) {
	for i, d := range c.diags {
		if i == maxErrors {
			emit(w, map[string]any{"fact": "truncated", "more": len(c.diags) - maxErrors})
			break
		}
		emit(w, d)
	}
}

// Check prints errors and a summary. facts adds declaration facts.
func Check(dir string, facts bool, w io.Writer) int {
	t0 := time.Now()
	m, err := load(dir)
	if err != nil {
		return fail(w, "load", err.Error(), "")
	}
	c := runCheck(m)
	c.writeDiags(w)
	if facts {
		for _, f := range c.res.Facts {
			if l := m.Index()[fmt.Sprint(f["id"])]; l != nil {
				file, a, _, _ := m.Where(l.Span)
				f["file"], f["line"] = file, a.Line
			}
			emit(w, f)
		}
	}
	emit(w, map[string]any{"fact": "summary", "ok": len(c.diags) == 0, "errors": len(c.diags),
		"packages": len(m.Prog.Packages), "funcs": c.res.Funcs, "revision": m.Revision(),
		"ms": time.Since(t0).Milliseconds()})
	if len(c.diags) > 0 {
		return ExitFail
	}
	return ExitOK
}

// DefaultOut is where build writes when -o is not given.
func DefaultOut(m *module.Module) string {
	return filepath.Join(m.Root, "bin", filepath.Base(m.Name))
}

// compileTo compiles p and writes the program to out.
func compileTo(m *module.Module, p *ir.Program, out string) (*compile.Output, error) {
	return compileToOpts(m, p, out, compile.CompileOpts{})
}

func compileToOpts(m *module.Module, p *ir.Program, out string, opts compile.CompileOpts) (*compile.Output, error) {
	o, err := compile.CompileAllOpts(p, opts)
	if err != nil {
		return nil, err
	}
	return o, module.ReplaceFile(out, o.Bin, 0o755)
}

// BuildOpts configures `ovid build`.
type BuildOpts struct {
	Target        string
	Out           string
	VerifyElide   bool
	VerifyTimeout int // per-VC Z3 timeout in ms (0 = default 2000ms)
	Z3Path        string
	Jobs          int  // parallel Z3 workers for --verify-elide
	NoCache       bool // disable Z3 verification cache
}

func Build(dir, out string, w io.Writer) int {
	return BuildWith(dir, BuildOpts{Out: out}, w)
}

// BuildWith compiles a module with optional passes and writes the executable
// and JSON build receipt.
func BuildWith(dir string, opts BuildOpts, w io.Writer) int {
	var builder compile.PortableBuilder
	defer builder.Close()
	return buildWith(dir, opts, w, &builder)
}

func buildWith(dir string, opts BuildOpts, w io.Writer, builder *compile.PortableBuilder) int {
	target, suffix, err := compile.Target(opts.Target)
	if err != nil {
		return fail(w, "compile", err.Error(), "")
	}
	if runtime.GOOS == "wasip1" && target != "linux/amd64" {
		return fail(w, "compile", "portable targets require a host with private build directories and process support", "")
	}
	if target != "linux/amd64" && opts.VerifyElide {
		return fail(w, "compile", "--verify-elide requires linux/amd64", "")
	}
	m, err := loadBuild(dir)
	if err != nil {
		return fail(w, "load", err.Error(), "")
	}
	c := runCheck(m)
	if len(c.diags) > 0 {
		c.writeDiags(w)
		emit(w, map[string]any{"ok": false, "errors": len(c.diags)})
		return ExitFail
	}
	out := opts.Out
	if out == "" {
		out = DefaultOut(m) + suffix
	}
	prog := serveProgram(m.Prog)
	if target != "linux/amd64" {
		bin, err := builder.Compile(prog, target)
		if err == nil {
			err = module.ReplaceFile(out, bin, 0755)
		}
		if err != nil {
			return fail(w, "compile", err.Error(), "")
		}
		emit(w, map[string]any{"ok": true, "output": out, "bytes": len(bin), "target": target})
		return ExitOK
	}
	var cOpts compile.CompileOpts
	var elideReceipt map[string]any
	if opts.VerifyElide {
		vt0 := time.Now()
		ms, err := verify.ExtractModuleSpecs(m)
		if err != nil {
			return fail(w, "spec", err.Error(), "check @requires, @ensures, @invariant, and @assert comment syntax")
		}
		z3Path, err := verify.FindZ3(opts.Z3Path)
		if err != nil {
			return fail(w, "verify", err.Error(), "install z3, set OVID_Z3, or pass --z3 <path>")
		}
		plan, err := verify.ComputeElisions(m, ms, prog, prog.Entry+".main", verify.Options{
			Z3Path:    z3Path,
			TimeoutMS: opts.VerifyTimeout,
			Jobs:      opts.Jobs,
			NoCache:   opts.NoCache,
		})
		if err != nil {
			return fail(w, "verify", err.Error(), "")
		}
		cOpts.ElideFuncs = plan.Funcs
		cOpts.ElideStmts = plan.Stmts
		elidedFuncs := plan.ElidedFuncs
		if elidedFuncs == nil {
			elidedFuncs = []string{}
		}
		elideReceipt = map[string]any{
			"elided_funcs": elidedFuncs,
			"elided_stmts": plan.ElidedStmts,
			"proved":       plan.Proved,
			"refuted":      plan.Refuted,
			"unknown":      plan.Unknown,
			"skipped":      plan.Skipped,
			"ms":           time.Since(vt0).Milliseconds(),
		}
	}
	o, err := compileToOpts(m, prog, out, cOpts)
	if runtime.GOOS == "wasip1" && os.IsExist(err) {
		if pe, ok := err.(*os.PathError); ok && pe.Path == out {
			return fail(w, "write", err.Error(), "WASI cannot overwrite an existing output. Choose a fresh -o path or remove the existing output first")
		}
	}
	if err != nil {
		return fail(w, "compile", err.Error(), "")
	}
	// syscalls: every system call the program can make, so that a sandbox
	// can allow those and no others.
	r := map[string]any{"ok": true, "output": out, "bytes": len(o.Bin), "syscalls": o.Syscalls}
	if opts.Target != "" {
		r["target"] = target
	}
	if o.SyscallsUnknown > 0 {
		r["syscalls_unknown"] = o.SyscallsUnknown
	}
	if elideReceipt != nil {
		elideReceipt["elided_checks"] = o.ElidedChecks
		r["verify_elide"] = elideReceipt
	}
	emit(w, r)
	return ExitOK
}

// Run builds to a temporary file and runs it with the given args. stdio is
// the program's; the exit code is the program's. If the build fails, or
// the program cannot be placed or started, ovid prints the errors and
// exits 125. If the program is killed by a signal,
// ovid writes one JSON line to stderr saying which, and for a fault the
// statement and calls it died in, and exits 128 + the signal number.
func Run(dir string, args []string, w io.Writer) int {
	return RunWith(dir, args, RunOpts{}, w)
}

// RunOpts changes how run runs the program.
type RunOpts struct {
	// JSON captures the program's output and reports how it ended as one
	// last line on w, in place of passing stdio and the exit code through.
	JSON bool
	// Timeout ends the program after this long; 0 is no limit.
	Timeout time.Duration
	// MaxOutput is how many bytes of stdout, and of stderr, the JSON record
	// keeps; 0 is DefaultRunOutput.
	MaxOutput int
	// NoConfine runs the program with the caller's own rights. By default,
	// on Linux x86-64, it runs under a seccomp filter of its own system
	// calls and, where the kernel has Landlock, a file system it can write
	// only in a fresh directory, its working directory.
	NoConfine bool
}

// DefaultRunOutput is how much of each output stream run --json keeps.
const DefaultRunOutput = 64 << 10

// ExitTimeout is run's exit code when its --timeout ended the program
// (the code timeout(1) uses).
const ExitTimeout = 124

// RunWith is Run with options. With JSON, the last line on w is
//
//	{"ok":true,"exit":N,"ms":N,"stdout":S,"stderr":S}
//
// and ok says the program was built and started, whatever its exit code;
// ovid then exits 0. A death by signal or timeout reads "signal" in place
// of "exit", with the crash fields. Output past MaxOutput is cut and
// "truncated" is true, with "stdout_bytes" and "stderr_bytes" the full sizes.
func RunWith(dir string, args []string, o RunOpts, w io.Writer) int {
	m, err := loadBuild(dir)
	if err != nil {
		fail(w, "load", err.Error(), "")
		return ExitBuild
	}
	c := runCheck(m)
	if len(c.diags) > 0 {
		c.writeDiags(w)
		emit(w, map[string]any{"ok": false, "errors": len(c.diags)})
		return ExitBuild
	}
	out, err := compile.CompileAll(serveProgram(m.Prog))
	if err != nil {
		fail(w, "compile", err.Error(), "")
		return ExitBuild
	}
	exe, marks := out.Bin, out.Marks
	// A missing temporary directory is not fatal yet: stage may still hold
	// the program in memory.
	tmpd, terr := hostfs.BuildDir()
	if terr == nil {
		defer os.RemoveAll(tmpd)
	}
	name := filepath.Base(m.Name)
	st, err := stage(exe, tmpd, name, 3)
	if terr != nil && err != nil {
		err = terr
	}
	if err != nil {
		fail(w, "run", err.Error(), stagingHint(err))
		return ExitBuild
	}
	defer st.done()
	pio := procIO{stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr, argv0: name}
	if st.extra != nil {
		pio.extra = []*os.File{st.extra}
	}
	if !o.NoConfine && confineSupported {
		pio.confine = newConfine(out.Syscalls, writableDir(), name)
		// Whatever happens next, an empty writable directory is not left.
		defer pio.confine.keepWritable()
		if err := pio.confine.unenforceable(); err != nil {
			fail(w, "run", err.Error(), tmpHint+"; or --no-confine")
			return ExitBuild
		}
	}
	var outc, errc *pipeCapture
	if o.JSON {
		if o.MaxOutput <= 0 {
			o.MaxOutput = DefaultRunOutput
		}
		if outc, err = newPipeCapture(o.MaxOutput); err == nil {
			if errc, err = newPipeCapture(o.MaxOutput); err != nil {
				outc.finish()
			}
		}
		if err != nil {
			fail(w, "run", err.Error(), "")
			return ExitBuild
		}
		pio.stdout, pio.stderr = outc.w, errc.w
	}
	// ^C goes to the program; ovid stays to report how it ended. Caught,
	// not ignored, so the program gets the default action.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGQUIT)
	defer signal.Stop(sigs)
	t0 := time.Now()
	pr := runProc(st.path, args, pio, o.Timeout)
	ms := time.Since(t0).Milliseconds()
	if o.JSON {
		stdout, outN := outc.finish()
		stderr, errN := errc.finish()
		if pr.err != nil {
			fail(w, "run", pr.err.Error(), tmpHint)
			return ExitBuild
		}
		r := map[string]any{"ok": true, "ms": ms}
		switch {
		case pr.exited:
			r["exit"] = pr.code
		case pr.timedOut:
			r["signal"] = "timeout"
			r["hint"] = fmt.Sprintf("killed after %s", o.Timeout)
		default:
			describeCrash(m, exe, marks, pr, pio.confine != nil, r)
		}
		cut := func(key string, b []byte, n int64) {
			if n > int64(len(b)) { // more was written than was kept
				r["truncated"], r[key+"_bytes"] = true, n
			}
			r[key] = string(b)
		}
		cut("stdout", stdout, outN)
		cut("stderr", stderr, errN)
		if pio.confine != nil {
			r["confined"] = pio.confine.applied()
			if dir := pio.confine.keepWritable(); dir != "" {
				r["writable"] = dir
			}
		}
		// ok still says the program ran; that it changed its own module is
		// reported beside it for the caller to weigh.
		moduleChanged(m, r)
		emit(w, r)
		return ExitOK
	}
	switch {
	case pr.err != nil:
		fail(w, "run", pr.err.Error(), tmpHint)
		return ExitBuild
	case pr.exited:
		return pr.code
	}
	r := map[string]any{"ok": false, "error": "killed", "exit": 128 + int(pr.signal)}
	describeCrash(m, exe, marks, pr, pio.confine != nil, r)
	if pr.timedOut {
		r["signal"], r["exit"] = "timeout", ExitTimeout
		r["hint"] = fmt.Sprintf("killed after %s", o.Timeout)
		emit(os.Stderr, r)
		return ExitTimeout
	}
	emit(os.Stderr, r)
	return 128 + int(pr.signal)
}

// Dump prints the program tree as JSON. A string literal that is not valid
// UTF-8 is written as value_hex, so the dump is valid JSON and loses nothing.
// The dump is one document and is not paged: pkg, if set, limits it to one
// package, and out, if set, sends it to a file (or a device) and prints a
// one-line receipt in its place.
func Dump(dir, pkg, out string, w io.Writer) int {
	m, err := load(dir)
	if err != nil {
		return fail(w, "load", err.Error(), "")
	}
	if len(m.Errors) > 0 {
		c := &checked{m: m, diags: m.Errors}
		c.writeDiags(w)
		emit(w, map[string]any{"ok": false, "errors": len(m.Errors)})
		return ExitFail
	}
	prog := *m.Prog
	prog.Revision = m.Revision()
	if pkg != "" {
		var keep []ir.Package
		var paths []string
		for _, p := range prog.Packages {
			paths = append(paths, p.Path)
			if p.Path == pkg {
				keep = append(keep, p)
			}
		}
		if len(keep) == 0 {
			return fail(w, "not_found", "no package "+pkg, "packages: "+strings.Join(paths, ", "))
		}
		prog.Packages = keep
	}
	// Encoded a func at a time, straight to where it goes: the document is
	// several times the module's source and is never held whole.
	if out == "" {
		if err := ir.Encode(w, &prog); err != nil {
			return fail(w, "dump", err.Error(), "")
		}
		return ExitOK
	}
	// Written in place, not by rename: out may be a device.
	if runtime.GOOS == "wasip1" {
		return fail(w, "write", "WASI cannot guarantee dump file permissions", "omit -o to print the dump")
	}
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return fail(w, "write", err.Error(), "")
	}
	cw := &countWriter{w: f}
	err = ir.Encode(cw, &prog)
	if err == nil {
		// Only what has storage behind it can be synced: a character
		// device (/dev/null) or a FIFO answers EINVAL to a sync that
		// has nothing to do.
		if st, serr := f.Stat(); serr == nil && (st.Mode().IsRegular() || st.Mode()&(os.ModeDevice|os.ModeCharDevice) == os.ModeDevice) {
			err = f.Sync()
		}
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fail(w, "write", err.Error(), "")
	}
	emit(w, map[string]any{"ok": true, "output": out, "bytes": cw.n, "revision": prog.Revision})
	return ExitOK
}

// countWriter counts the bytes written through it.
type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
