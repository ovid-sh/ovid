package verify

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"ovid/internal/ir"
	"ovid/internal/module"
)

// Options configures Z3 execution, concurrency, and verification caching.
type Options struct {
	Z3Path    string
	TimeoutMS int    // per-VC Z3 timeout; defaults to 2000ms
	Jobs      int    // parallel Z3 workers; <= 0 defaults to min(runtime.NumCPU(), 8)
	NoCache   bool   // disable on-disk content-addressed verification cache
	CacheDir  string // override cache directory (empty = user cache dir)
}

// FuncTarget pairs a package with one of its functions to verify.
type FuncTarget struct {
	Pkg *ir.Package
	Fn  *ir.Func
}

// CheckFailure describes a single refuted or unknown verification condition.
type CheckFailure struct {
	Kind           string            `json:"kind"`
	StmtID         string            `json:"stmt_id,omitempty"`
	File           string            `json:"file,omitempty"`
	Line           int               `json:"line,omitempty"`
	Source         string            `json:"source,omitempty"`
	Detail         string            `json:"detail"`
	Hint           string            `json:"hint,omitempty"`
	Status         string            `json:"status"` // "refuted" or "unknown"
	Counterexample map[string]string `json:"counterexample,omitempty"`
}

// FuncResult is the verification verdict for a single function.
type FuncResult struct {
	Fact        string         `json:"fact"`
	Func        string         `json:"func"`
	Status      string         `json:"status"` // "proved", "refuted", "unknown", "skipped"
	Checks      int            `json:"checks"`
	Failures    []CheckFailure `json:"failures,omitempty"`
	SkipReason  string         `json:"skip_reason,omitempty"`
	MS          int64          `json:"ms"`
	ProvedStmts []string       `json:"-"`
}

func computeProvedStmts(plan *funcPlan, failures []CheckFailure) []string {
	failedStmt := make(map[string]bool, len(failures))
	for _, f := range failures {
		if f.StmtID != "" {
			failedStmt[f.StmtID] = true
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, item := range plan.vcs {
		if item.stmtID == "" || failedStmt[item.stmtID] || seen[item.stmtID] {
			continue
		}
		if item.kind == "overflow" || item.kind == "bounds" {
			seen[item.stmtID] = true
			out = append(out, item.stmtID)
		}
	}
	sort.Strings(out)
	return out
}

// FindZ3 locates a z3 executable on PATH, via OVID_Z3, or in /nix/store.
func FindZ3(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	if env := os.Getenv("OVID_Z3"); env != "" {
		return env, nil
	}
	if p, err := exec.LookPath("z3"); err == nil {
		return p, nil
	}
	matches, _ := filepath.Glob("/nix/store/*-z3-*/bin/z3")
	sort.Strings(matches)
	for i := len(matches) - 1; i >= 0; i-- {
		if st, err := os.Stat(matches[i]); err == nil && !st.IsDir() {
			return matches[i], nil
		}
	}
	return "", fmt.Errorf("z3 not found; set OVID_Z3 or install z3")
}

// VerifyModule verifies all non-std functions in m (unless includeStd is true).
func VerifyModule(m *module.Module, opts Options, includeStd bool) ([]FuncResult, error) {
	ms, err := ExtractModuleSpecs(m)
	if err != nil {
		return nil, err
	}
	var targets []FuncTarget
	for pi := range m.Prog.Packages {
		pkg := &m.Prog.Packages[pi]
		if !includeStd && m.Std[pkg.Path] {
			continue
		}
		for fi := range pkg.Funcs {
			targets = append(targets, FuncTarget{Pkg: pkg, Fn: &pkg.Funcs[fi]})
		}
	}
	return VerifyFuncs(m, ms, targets, opts)
}

// VerifyFunc runs VCGen and Z3 on a single function.
func VerifyFunc(m *module.Module, ms *ModuleSpecs, pkg *ir.Package, fn *ir.Func, opts Options) (FuncResult, error) {
	res, err := VerifyFuncs(m, ms, []FuncTarget{{Pkg: pkg, Fn: fn}}, opts)
	if err != nil {
		return FuncResult{}, err
	}
	return res[0], nil
}

type verifyJob struct {
	idx      int
	fnID     string
	plan     *funcPlan
	cacheKey string
}

// VerifyFuncs verifies all targets (using serial VCGen, optional on-disk cache,
// and a bounded pool of persistent Z3 workers), preserving targets order.
func VerifyFuncs(m *module.Module, ms *ModuleSpecs, targets []FuncTarget, opts Options) ([]FuncResult, error) {
	return VerifyFuncsContext(context.Background(), m, ms, targets, opts)
}

// VerifyFuncsContext waits for every solver to exit before returning, including
// on cancellation. Callers can then safely release the module write lock.
func VerifyFuncsContext(ctx context.Context, m *module.Module, ms *ModuleSpecs, targets []FuncTarget, opts Options) ([]FuncResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, nil
	}
	timeoutMS := opts.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = 2000
	}

	results := make([]FuncResult, len(targets))
	var needZ3 []verifyJob
	for i, t := range targets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		t0 := time.Now()
		plan := buildFuncPlan(m, ms, t.Pkg, t.Fn)
		if plan.skipReason != "" {
			results[i] = FuncResult{
				Fact:       "verify",
				Func:       t.Fn.ID,
				Status:     "skipped",
				SkipReason: plan.skipReason,
				MS:         time.Since(t0).Milliseconds(),
			}
			continue
		}
		if len(plan.vcs) == 0 {
			results[i] = FuncResult{
				Fact:   "verify",
				Func:   t.Fn.ID,
				Status: "proved",
				Checks: 0,
				MS:     time.Since(t0).Milliseconds(),
			}
			continue
		}
		needZ3 = append(needZ3, verifyJob{
			idx:  i,
			fnID: t.Fn.ID,
			plan: plan,
		})
	}

	if len(needZ3) == 0 {
		return results, nil
	}

	z3Path, err := FindZ3(opts.Z3Path)
	if err != nil {
		return nil, err
	}

	cacheDir, cacheEnabled := resolveCacheDir(opts)
	var z3ID string
	if cacheEnabled {
		z3ID, cacheEnabled = z3Identity(z3Path)
	}

	var queue []verifyJob
	for _, job := range needZ3 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if cacheEnabled {
			job.cacheKey = planCacheKey(z3ID, timeoutMS, job.plan)
			if cr, hit := loadCacheEntry(cacheDir, job.cacheKey); hit {
				results[job.idx] = FuncResult{
					Fact:        "verify",
					Func:        job.fnID,
					Status:      cr.Status,
					Checks:      cr.Checks,
					Failures:    cr.Failures,
					MS:          0,
					ProvedStmts: cr.ProvedStmts,
				}
				continue
			}
		}
		queue = append(queue, job)
	}

	if len(queue) == 0 {
		return results, nil
	}

	nWorkers := opts.Jobs
	if nWorkers <= 0 {
		nWorkers = runtime.NumCPU()
		if nWorkers > 8 {
			nWorkers = 8
		}
	}
	if nWorkers < 1 {
		nWorkers = 1
	}
	if nWorkers > len(queue) {
		nWorkers = len(queue)
	}

	ch := make(chan verifyJob, len(queue))
	for _, job := range queue {
		ch <- job
	}
	close(ch)

	workers, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup

	for wi := 0; wi < nWorkers; wi++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			zw, err := startZ3Worker(workers, z3Path, timeoutMS)
			if err != nil {
				cancel(err)
				return
			}
			var workerErr error
			defer func() {
				cerr := zw.close(workerErr != nil)
				if workerErr != nil {
					// Wait joins the stderr copier before we read its buffer.
					if zw.stderr.Len() > 0 {
						workerErr = fmt.Errorf("%w (%s)", workerErr, zw.stderr.String())
					}
					cancel(workerErr)
				} else if cerr != nil {
					cancel(cerr)
				}
			}()
			first := true
			for job := range ch {
				if workers.Err() != nil {
					return
				}
				jt0 := time.Now()
				failures, err := zw.runPlan(timeoutMS, job.plan, !first)
				first = false
				if err != nil {
					workerErr = err
					return
				}
				status := "proved"
				for _, f := range failures {
					if f.Status == "refuted" {
						status = "refuted"
						break
					}
					status = "unknown"
				}
				provedStmts := computeProvedStmts(job.plan, failures)
				results[job.idx] = FuncResult{
					Fact:        "verify",
					Func:        job.fnID,
					Status:      status,
					Checks:      len(job.plan.vcs),
					Failures:    failures,
					MS:          time.Since(jt0).Milliseconds(),
					ProvedStmts: provedStmts,
				}
				if cacheEnabled && job.cacheKey != "" {
					saveCacheEntry(cacheDir, job.cacheKey, cachedResult{
						Status:      status,
						Checks:      len(job.plan.vcs),
						Failures:    failures,
						ProvedStmts: provedStmts,
					})
				}
			}
		}()
	}
	wg.Wait()
	if err := context.Cause(workers); err != nil {
		return nil, err
	}
	return results, nil
}

type z3Worker struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	r      *bufio.Reader
	stderr bytes.Buffer
}

func startZ3Worker(ctx context.Context, z3Path string, timeoutMS int) (*z3Worker, error) {
	cmd := exec.CommandContext(ctx, z3Path, "-in", fmt.Sprintf("-t:%d", timeoutMS))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	zw := &z3Worker{
		cmd:   cmd,
		stdin: stdin,
		r:     bufio.NewReader(stdout),
	}
	cmd.Stderr = &zw.stderr
	// A wrapper may pass the pipes to another process. Unblock runPlan even
	// when a descendant keeps the other ends open after the solver dies.
	cmd.Cancel = func() error {
		err := cmd.Process.Kill()
		_ = stdout.Close()
		_ = stdin.Close()
		return err
	}
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return zw, nil
}

func (zw *z3Worker) kill() {
	if zw.cmd.Process != nil {
		_ = zw.cmd.Process.Kill()
	}
}

func (zw *z3Worker) close(forceKill bool) error {
	if forceKill {
		zw.kill()
		_ = zw.stdin.Close()
		_ = zw.cmd.Wait()
		return nil
	}
	_ = zw.stdin.Close()
	if err := zw.cmd.Wait(); err != nil {
		return fmt.Errorf("z3 exited with %w: %s", err, zw.stderr.String())
	}
	return nil
}

func (zw *z3Worker) runPlan(timeoutMS int, plan *funcPlan, needReset bool) ([]CheckFailure, error) {
	var hdr strings.Builder
	if needReset {
		hdr.WriteString("(reset)\n")
	}
	fmt.Fprintf(&hdr, "(set-option :timeout %d)\n", timeoutMS)
	hdr.WriteString(plan.prelude)
	if _, err := io.WriteString(zw.stdin, hdr.String()); err != nil {
		zw.kill()
		return nil, err
	}

	var failures []CheckFailure
	for _, item := range plan.vcs {
		var q strings.Builder
		q.WriteString("(push 1)\n")
		for _, p := range item.pc {
			q.WriteString("(assert ")
			q.WriteString(p)
			q.WriteString(")\n")
		}
		q.WriteString("(assert (not ")
		q.WriteString(item.cond)
		q.WriteString("))\n(check-sat)\n")
		if _, err := io.WriteString(zw.stdin, q.String()); err != nil {
			zw.kill()
			return nil, fmt.Errorf("z3 write: %w", err)
		}
		line, err := readNonEmptyLine(zw.r)
		if err != nil {
			zw.kill()
			return nil, fmt.Errorf("z3 read: %w", err)
		}
		ans := strings.TrimSpace(line)
		if strings.HasPrefix(ans, "(error") {
			zw.kill()
			return nil, fmt.Errorf("z3 error on vc %s: %s", item.detail, ans)
		}
		switch ans {
		case "unsat":
			// Proved.
		case "sat":
			ce := map[string]string{}
			if len(item.watch) > 0 {
				var names []string
				labels := make([]string, len(item.watch))
				for i, w := range item.watch {
					names = append(names, w.smt)
					labels[i] = w.label
				}
				if _, err := fmt.Fprintf(zw.stdin, "(get-value (%s))\n", strings.Join(names, " ")); err != nil {
					zw.kill()
					return nil, err
				}
				sexp, err := readSexp(zw.r)
				if err != nil {
					zw.kill()
					return nil, err
				}
				ce = parseGetValue(sexp, item.watch)
			}
			failures = append(failures, CheckFailure{
				Kind:           item.kind,
				StmtID:         item.stmtID,
				File:           item.file,
				Line:           item.line,
				Source:         item.source,
				Detail:         item.detail,
				Hint:           failureHint(item.kind, "refuted", item.detail),
				Status:         "refuted",
				Counterexample: ce,
			})
		default:
			failures = append(failures, CheckFailure{
				Kind:   item.kind,
				StmtID: item.stmtID,
				File:   item.file,
				Line:   item.line,
				Source: item.source,
				Detail: item.detail + " (z3: " + ans + ")",
				Hint:   failureHint(item.kind, "unknown", item.detail),
				Status: "unknown",
			})
		}
		if _, err := io.WriteString(zw.stdin, "(pop 1)\n"); err != nil {
			zw.kill()
			return nil, err
		}
	}
	return failures, nil
}

func failureHint(kind, status, detail string) string {
	if status == "unknown" {
		return "Z3 timed out or returned unknown; simplify nonlinear expressions, strengthen loop // @invariant, or increase --timeout"
	}
	switch kind {
	case "overflow":
		return "guard operands against i64 bounds (if-check or // @requires), strengthen loop // @invariant, or use wadd/wsub/wmul for wrapping arithmetic"
	case "div_zero":
		return "guard the divisor against 0 (and MinInt64 / -1 for signed / and %), or add // @requires"
	case "bounds":
		if strings.Contains(detail, "negative length") {
			return "ensure the length passed to bytes(p, n) is >= 0 via an if-check or // @requires"
		}
		if strings.Contains(detail, "slice") {
			return "ensure 0 <= lo && lo <= hi && hi <= len(b) before slicing, or add // @requires or loop // @invariant"
		}
		return "ensure 0 <= index && index < len(...) before indexing, or add // @requires or loop // @invariant"
	case "null_deref":
		return "check pointer != 0 as *T before dereferencing, or add // @requires p != 0 as *T"
	case "requires":
		return "satisfy the callee's @requires before the call (add a guard, propagate // @requires, or strengthen loop // @invariant)"
	case "ensures":
		return "strengthen the implementation or loop // @invariant so every return path satisfies // @ensures"
	case "invariant_init":
		return "ensure // @invariant holds immediately before entering the while loop"
	case "invariant_step":
		return "strengthen or adjust // @invariant so it is preserved across every loop iteration"
	case "assert":
		return "add guards, // @requires, or loop // @invariant sufficient to prove this // @assert"
	default:
		return ""
	}
}

func readNonEmptyLine(r *bufio.Reader) (string, error) {
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return line, err
		}
		if strings.TrimSpace(line) != "" {
			return line, nil
		}
	}
}

func readSexp(r *bufio.Reader) (string, error) {
	var b strings.Builder
	depth := 0
	started := false
	inStr := false
	for {
		ch, err := r.ReadByte()
		if err != nil {
			return b.String(), err
		}
		if !started {
			if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
				continue
			}
			started = true
		}
		b.WriteByte(ch)
		if ch == '"' {
			inStr = !inStr
			continue
		}
		if !inStr {
			if ch == '(' {
				depth++
			} else if ch == ')' {
				depth--
				if depth <= 0 {
					return b.String(), nil
				}
			}
		}
	}
}

func parseGetValue(sexp string, watch []watchVar) map[string]string {
	tokens := tokenizeSexp(sexp)
	// Outer form is ( (key val) (key val) ... )
	out := map[string]string{}
	// Strip outer parens.
	if len(tokens) < 2 || tokens[0] != "(" {
		return out
	}
	i := 1
	idx := 0
	for i < len(tokens)-1 && idx < len(watch) {
		if tokens[i] != "(" {
			i++
			continue
		}
		// Find matching ')' for this pair.
		depth := 0
		j := i
		for j < len(tokens) {
			if tokens[j] == "(" {
				depth++
			} else if tokens[j] == ")" {
				depth--
				if depth == 0 {
					break
				}
			}
			j++
		}
		if j >= len(tokens) {
			break
		}
		// Inside ( key-sexp val-sexp )
		inner := tokens[i+1 : j]
		valStart := 1
		if len(inner) > 0 && inner[0] == "(" {
			d := 0
			for valStart = 0; valStart < len(inner); valStart++ {
				if inner[valStart] == "(" {
					d++
				} else if inner[valStart] == ")" {
					d--
					if d == 0 {
						valStart++
						break
					}
				}
			}
		}
		if valStart < len(inner) {
			out[watch[idx].label] = formatSMTVal(inner[valStart:])
		}
		idx++
		i = j + 1
	}
	return out
}

func tokenizeSexp(s string) []string {
	var out []string
	i := 0
	for i < len(s) {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			i++
			continue
		}
		if c == '(' || c == ')' {
			out = append(out, string(c))
			i++
			continue
		}
		j := i
		for j < len(s) && s[j] != ' ' && s[j] != '\t' && s[j] != '\n' && s[j] != '\r' && s[j] != '(' && s[j] != ')' {
			j++
		}
		out = append(out, s[i:j])
		i = j
	}
	return out
}

func formatSMTVal(toks []string) string {
	if len(toks) == 4 && toks[0] == "(" && toks[1] == "-" && toks[3] == ")" {
		return "-" + toks[2]
	}
	return strings.Join(toks, " ")
}
