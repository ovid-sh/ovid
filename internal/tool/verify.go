package tool

import (
	"context"
	"fmt"
	"io"
	"time"

	"ovid/internal/ir"
	"ovid/internal/module"
	"ovid/internal/verify"
)

// VerifyOpts configures `ovid verify`.
type VerifyOpts struct {
	Pkg        string
	Func       string
	IncludeStd bool
	TimeoutMS  int
	Z3Path     string
	Jobs       int
	NoCache    bool
}

type verifyTarget = verify.FuncTarget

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
			targets = append(targets, verifyTarget{Pkg: pkg, Fn: fn})
		}
	}
	if (opts.Pkg != "" || opts.Func != "") && len(targets) == 0 {
		return fail(w, "not_found", fmt.Sprintf("no functions matched filter (pkg=%q func=%q)", opts.Pkg, opts.Func), "pass --std to include standard library packages, or run `ovid outline`")
	}

	vOpts := verify.Options{
		Z3Path:    z3Path,
		TimeoutMS: opts.TimeoutMS,
		Jobs:      opts.Jobs,
		NoCache:   opts.NoCache,
	}
	results, err := verify.VerifyFuncs(m, ms, targets, vOpts)
	if err != nil {
		return fail(w, "verify", err.Error(), "")
	}
	var proved, refuted, unknown, skipped int
	for _, res := range results {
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

func touchedFuncs(nm *module.Module, sps []*splice) []verifyTarget {
	type interval struct{ lo, hi int }
	byFile := map[string][]interval{}
	for _, s := range sps {
		byFile[s.abs] = append(byFile[s.abs], interval{s.newOff, s.newOff + len(s.text)})
	}
	touched := map[string]bool{}
	for pi := range nm.Prog.Packages {
		pkg := &nm.Prog.Packages[pi]
		if nm.Std[pkg.Path] {
			continue
		}
		for fi := range pkg.Funcs {
			fn := &pkg.Funcs[fi]
			if fn.Span.File < 0 || fn.Span.File >= len(nm.Files) {
				continue
			}
			f := nm.Files[fn.Span.File]
			ivs := byFile[f.Abs]
			if len(ivs) == 0 {
				continue
			}
			fnStart := module.DocStart(f.Src, fn.Span.Off)
			fnEnd := fn.Span.End
			for _, iv := range ivs {
				if iv.lo <= fnEnd && iv.hi >= fnStart {
					touched[pkg.Path+"."+fn.Name] = true
					break
				}
			}
		}
	}
	var targets []verifyTarget
	seen := map[*ir.Func]bool{}
	for pi := range nm.Prog.Packages {
		pkg := &nm.Prog.Packages[pi]
		if nm.Std[pkg.Path] {
			continue
		}
		for fi := range pkg.Funcs {
			fn := &pkg.Funcs[fi]
			add := touched[pkg.Path+"."+fn.Name]
			if !add {
				for _, st := range fn.Body {
					if st == nil {
						continue
					}
					st.Walk(func(n *ir.Node) {
						if n != nil && n.Op == "call" && !add {
							cp := n.Pkg
							if cp == "" {
								cp = pkg.Path
							}
							if touched[cp+"."+n.Func] {
								add = true
							}
						}
					})
					if add {
						break
					}
				}
			}
			if add && !seen[fn] {
				seen[fn] = true
				targets = append(targets, verifyTarget{Pkg: pkg, Fn: fn})
			}
		}
	}
	return targets
}

func verifyEdit(ctx context.Context, w io.Writer, nm *module.Module, sps []*splice, o EditOpts) (map[string]any, int) {
	ms, err := verify.ExtractModuleSpecs(nm)
	if err != nil {
		return nil, fail(w, "spec", err.Error()+"; nothing was written", "check @requires, @ensures, @invariant, and @assert comment syntax")
	}
	z3Path, err := verify.FindZ3(o.Z3Path)
	if err != nil {
		return nil, fail(w, "verify", err.Error()+"; nothing was written", "install z3, set OVID_Z3, or pass --z3 <path>")
	}
	targets := touchedFuncs(nm, sps)
	vOpts := verify.Options{Z3Path: z3Path, TimeoutMS: o.VerifyTimeoutMS}
	results, err := verify.VerifyFuncsContext(ctx, nm, ms, targets, vOpts)
	if ctx.Err() != nil {
		return nil, fail(w, "canceled", ctx.Err().Error(), "")
	}
	if err != nil {
		return nil, fail(w, "verify", err.Error()+"; nothing was written", "")
	}
	var proved, refuted, unknown, skipped int
	for _, res := range results {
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
	if refuted > 0 || unknown > 0 {
		emit(w, map[string]any{
			"ok":       false,
			"error":    "verify",
			"message":  "verification failed for edited code; nothing was written",
			"proved":   proved,
			"refuted":  refuted,
			"unknown":  unknown,
			"skipped":  skipped,
			"revision": nm.Revision(),
			"hint":     "fix the refuted/unknown checks above, or drop --verify to write anyway",
		})
		return nil, ExitFail
	}
	return map[string]any{
		"ok":      true,
		"proved":  proved,
		"refuted": 0,
		"unknown": 0,
		"skipped": skipped,
	}, ExitOK
}
