package tool

import (
	"fmt"
	"io"
	"time"

	"ovid/internal/ir"
	"ovid/internal/verify"
)

// VerifyOpts configures `ovid verify`.
type VerifyOpts struct {
	Pkg        string
	Func       string
	IncludeStd bool
	TimeoutMS  int
	Z3Path     string
}

type verifyTarget struct {
	pkg *ir.Package
	fn  *ir.Func
}

// Verify runs deductive formal verification (VCGen + Z3) across the module
// and writes per-function JSONL records followed by a summary line.
func Verify(dir string, opts VerifyOpts, w io.Writer) int {
	t0 := time.Now()
	m, err := load(dir)
	if err != nil {
		return fail(w, "load", err.Error(), "")
	}
	c := runCheck(m)
	if len(c.diags) > 0 {
		c.writeDiags(w)
		emit(w, map[string]any{
			"fact":     "summary",
			"ok":       false,
			"errors":   len(c.diags),
			"revision": m.Revision(),
			"ms":       time.Since(t0).Milliseconds(),
		})
		return ExitFail
	}
	ms, err := verify.ExtractModuleSpecs(m)
	if err != nil {
		return fail(w, "spec", err.Error(), "check @requires, @ensures, @invariant, and @assert comment syntax")
	}
	z3Path, err := verify.FindZ3(opts.Z3Path)
	if err != nil {
		return fail(w, "verify", err.Error(), "install z3, set OVID_Z3, or pass --z3 <path>")
	}

	var targets []verifyTarget
	for pi := range m.Prog.Packages {
		pkg := &m.Prog.Packages[pi]
		if m.Std[pkg.Path] && !opts.IncludeStd && opts.Pkg != pkg.Path {
			continue
		}
		if opts.Pkg != "" && pkg.Path != opts.Pkg {
			continue
		}
		for fi := range pkg.Funcs {
			fn := &pkg.Funcs[fi]
			if opts.Func != "" && fn.ID != opts.Func && pkg.Path+"."+fn.Name != opts.Func && fn.Name != opts.Func {
				continue
			}
			targets = append(targets, verifyTarget{pkg: pkg, fn: fn})
		}
	}
	if (opts.Pkg != "" || opts.Func != "") && len(targets) == 0 {
		return fail(w, "not_found", fmt.Sprintf("no functions matched filter (pkg=%q func=%q)", opts.Pkg, opts.Func), "pass --std to include standard library packages, or run `ovid outline`")
	}

	vOpts := verify.Options{Z3Path: z3Path, TimeoutMS: opts.TimeoutMS}
	var proved, refuted, unknown, skipped int
	for _, t := range targets {
		res, err := verify.VerifyFunc(m, ms, t.pkg, t.fn, vOpts)
		if err != nil {
			return fail(w, "verify", err.Error(), "")
		}
		emit(w, res)
		switch res.Status {
		case "proved":
			proved++
		case "refuted":
			refuted++
		case "unknown":
			unknown++
		case "skipped":
			skipped++
		}
	}

	ok := refuted == 0 && unknown == 0
	emit(w, map[string]any{
		"fact":     "summary",
		"ok":       ok,
		"proved":   proved,
		"refuted":  refuted,
		"unknown":  unknown,
		"skipped":  skipped,
		"revision": m.Revision(),
		"ms":       time.Since(t0).Milliseconds(),
	})
	if ok {
		return ExitOK
	}
	return ExitFail
}
