package verify

import (
	"sort"

	"ovid/internal/ir"
	"ovid/internal/module"
)

// ElisionPlan records which reachable functions or individual statements may
// soundly elide runtime overflow and bounds checks, along with verification
// tallies.
type ElisionPlan struct {
	Funcs       map[string]bool // fn.ID -> entire func safe to elide
	Stmts       map[string]bool // st.ID -> individual stmt safe to elide (in non-elided funcs)
	ElidedFuncs []string        // sorted fn.IDs in Funcs
	ElidedStmts int             // count of individually elided statement IDs
	Proved      int
	Refuted     int
	Unknown     int
	Skipped     int
}

type modFuncPair struct {
	pkg *ir.Package
	fn  *ir.Func
}

// ComputeElisions verifies reachable functions in prog (matched against m)
// and computes the axiom-free, precondition-safe set of functions whose
// runtime overflow and bounds checks can be soundly elided.
// rootKey is "pkg.func" (typically prog.Entry + ".main").
func ComputeElisions(m *module.Module, ms *ModuleSpecs, prog *ir.Program, rootKey string, opts Options) (*ElisionPlan, error) {
	if ms == nil {
		var err error
		ms, err = ExtractModuleSpecs(m)
		if err != nil {
			return nil, err
		}
	}
	z3Path, err := FindZ3(opts.Z3Path)
	if err != nil {
		return nil, err
	}
	opts.Z3Path = z3Path
	if opts.TimeoutMS <= 0 {
		opts.TimeoutMS = 2000
	}

	if prog == nil {
		prog = m.Prog
	}
	if rootKey == "" {
		rootKey = prog.Entry + ".main"
	}

	// Build reachability and call graph over prog from rootKey.
	progFuncs := map[string]*ir.Func{}
	progPkgOf := map[string]string{}
	for i := range prog.Packages {
		pkg := &prog.Packages[i]
		for fi := range pkg.Funcs {
			key := pkg.Path + "." + pkg.Funcs[fi].Name
			progFuncs[key] = &pkg.Funcs[fi]
			progPkgOf[key] = pkg.Path
		}
	}

	live := map[string]bool{}
	callees := map[string]map[string]bool{}
	callers := map[string]map[string]bool{}
	work := []string{rootKey}
	for len(work) > 0 {
		key := work[len(work)-1]
		work = work[:len(work)-1]
		fn := progFuncs[key]
		if live[key] || fn == nil {
			continue
		}
		live[key] = true
		pkgPath := progPkgOf[key]
		if callees[key] == nil {
			callees[key] = map[string]bool{}
		}
		for _, st := range fn.Body {
			if st == nil {
				continue
			}
			st.Walk(func(n *ir.Node) {
				if n == nil || n.Op != "call" {
					return
				}
				cp := n.Pkg
				if cp == "" {
					cp = pkgPath
				}
				ck := cp + "." + n.Func
				callees[key][ck] = true
				if callers[ck] == nil {
					callers[ck] = map[string]bool{}
				}
				callers[ck][key] = true
				if !live[ck] {
					work = append(work, ck)
				}
			})
		}
	}

	plan := &ElisionPlan{
		Funcs: map[string]bool{},
		Stmts: map[string]bool{},
	}

	// Map module funcs (which ms keys on and vcgen verifies) and run verification
	// in parallel on reachable ones, preserving deterministic order.
	keyToMod := map[string]modFuncPair{}
	var targets []FuncTarget
	var targetKeys []string
	for pi := range m.Prog.Packages {
		pkg := &m.Prog.Packages[pi]
		for fi := range pkg.Funcs {
			fn := &pkg.Funcs[fi]
			key := pkg.Path + "." + fn.Name
			keyToMod[key] = modFuncPair{pkg: pkg, fn: fn}
			if !live[key] {
				continue
			}
			targets = append(targets, FuncTarget{Pkg: pkg, Fn: fn})
			targetKeys = append(targetKeys, key)
		}
	}

	results, err := VerifyFuncs(m, ms, targets, opts)
	if err != nil {
		return nil, err
	}

	bodyProved := map[string]bool{}
	resultsByKey := map[string]FuncResult{}
	for i, res := range results {
		key := targetKeys[i]
		resultsByKey[key] = res
		switch res.Status {
		case "proved":
			plan.Proved++
			bodyProved[key] = true
		case "refuted":
			plan.Refuted++
		case "unknown":
			plan.Unknown++
		case "skipped":
			plan.Skipped++
		}
	}

	isAxiomFree := func(key string) bool {
		for ck := range callees[key] {
			pair, exists := keyToMod[ck]
			if !exists {
				continue
			}
			sp := ms.Funcs[pair.fn]
			if sp != nil && len(sp.Ensures) > 0 && !bodyProved[ck] {
				return false
			}
		}
		return true
	}

	// Fixed-point axiom-free closure: a proved body calling a callee whose
	// @ensures was NOT proved cannot rely on that unverified axiom for elision.
	for changed := true; changed; {
		changed = false
		for key, ok := range bodyProved {
			if !ok {
				continue
			}
			if !isAxiomFree(key) {
				bodyProved[key] = false
				changed = true
			}
		}
	}

	// Fixed-point precondition-safe closure: a function with @requires may only
	// elide checks if it is not the program entry point AND every reachable
	// caller is itself safe (so the caller actually verified the call's @requires).
	safe := map[string]bool{}
	for key, ok := range bodyProved {
		if ok {
			safe[key] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for key, ok := range safe {
			if !ok {
				continue
			}
			pair := keyToMod[key]
			sp := ms.Funcs[pair.fn]
			if sp == nil || len(sp.Requires) == 0 {
				continue
			}
			if key == rootKey {
				safe[key] = false
				changed = true
				continue
			}
			for caller := range callers[key] {
				if !safe[caller] {
					safe[key] = false
					changed = true
					break
				}
			}
		}
	}

	for key, ok := range safe {
		if ok {
			fn := keyToMod[key].fn
			if fn.ID != "" {
				plan.Funcs[fn.ID] = true
				plan.ElidedFuncs = append(plan.ElidedFuncs, fn.ID)
			}
			continue
		}
	}

	// Per-statement elision for non-elided reachable functions: a proved
	// overflow/bounds statement is safe to elide when the function was not
	// skipped, relies on no unproved callee @ensures axioms, has satisfied
	// preconditions at all reachable callers, and has no refuted/unknown
	// ghost assumptions (invariant/assert/requires).
	for _, key := range targetKeys {
		if safe[key] {
			continue
		}
		res := resultsByKey[key]
		if res.Status == "skipped" || len(res.ProvedStmts) == 0 {
			continue
		}
		if !isAxiomFree(key) || hasUncheckedAssumptionFailure(res.Failures) {
			continue
		}
		sp := ms.Funcs[keyToMod[key].fn]
		if sp != nil && len(sp.Requires) > 0 {
			if key == rootKey {
				continue
			}
			allSafe := true
			for caller := range callers[key] {
				if !safe[caller] {
					allSafe = false
					break
				}
			}
			if !allSafe {
				continue
			}
		}
		for _, stID := range res.ProvedStmts {
			plan.Stmts[stID] = true
		}
	}

	plan.ElidedStmts = len(plan.Stmts)
	sort.Strings(plan.ElidedFuncs)
	return plan, nil
}

func hasUncheckedAssumptionFailure(failures []CheckFailure) bool {
	for _, f := range failures {
		switch f.Kind {
		case "invariant_init", "invariant_step", "assert", "requires":
			return true
		}
	}
	return false
}
