package verify

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ovid/internal/ir"
	"ovid/internal/module"
)

// Options configures Z3 execution.
type Options struct {
	Z3Path    string
	TimeoutMS int // per-VC Z3 timeout; defaults to 2000ms
}

// CheckFailure describes a single refuted or unknown verification condition.
type CheckFailure struct {
	Kind           string            `json:"kind"`
	StmtID         string            `json:"stmt_id,omitempty"`
	File           string            `json:"file,omitempty"`
	Line           int               `json:"line,omitempty"`
	Source         string            `json:"source,omitempty"`
	Detail         string            `json:"detail"`
	Status         string            `json:"status"` // "refuted" or "unknown"
	Counterexample map[string]string `json:"counterexample,omitempty"`
}

// FuncResult is the verification verdict for a single function.
type FuncResult struct {
	Fact       string         `json:"fact"`
	Func       string         `json:"func"`
	Status     string         `json:"status"` // "proved", "refuted", "unknown", "skipped"
	Checks     int            `json:"checks"`
	Failures   []CheckFailure `json:"failures,omitempty"`
	SkipReason string         `json:"skip_reason,omitempty"`
	MS         int64          `json:"ms"`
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
	z3Path, err := FindZ3(opts.Z3Path)
	if err != nil {
		return nil, err
	}
	opts.Z3Path = z3Path
	if opts.TimeoutMS <= 0 {
		opts.TimeoutMS = 2000
	}
	ms, err := ExtractModuleSpecs(m)
	if err != nil {
		return nil, err
	}
	var results []FuncResult
	for pi := range m.Prog.Packages {
		pkg := &m.Prog.Packages[pi]
		if !includeStd && m.Std[pkg.Path] {
			continue
		}
		for fi := range pkg.Funcs {
			fn := &pkg.Funcs[fi]
			res, err := VerifyFunc(m, ms, pkg, fn, opts)
			if err != nil {
				return nil, err
			}
			results = append(results, res)
		}
	}
	return results, nil
}

// VerifyFunc runs VCGen and Z3 on a single function.
func VerifyFunc(m *module.Module, ms *ModuleSpecs, pkg *ir.Package, fn *ir.Func, opts Options) (FuncResult, error) {
	t0 := time.Now()
	plan := buildFuncPlan(m, ms, pkg, fn)
	if plan.skipReason != "" {
		return FuncResult{
			Fact:       "verify",
			Func:       fn.ID,
			Status:     "skipped",
			SkipReason: plan.skipReason,
			MS:         time.Since(t0).Milliseconds(),
		}, nil
	}
	if len(plan.vcs) == 0 {
		return FuncResult{
			Fact:   "verify",
			Func:   fn.ID,
			Status: "proved",
			Checks: 0,
			MS:     time.Since(t0).Milliseconds(),
		}, nil
	}
	z3Path, err := FindZ3(opts.Z3Path)
	if err != nil {
		return FuncResult{}, err
	}
	timeoutMS := opts.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = 2000
	}
	failures, err := checkVCsWithZ3(z3Path, timeoutMS, plan)
	if err != nil {
		return FuncResult{}, err
	}
	status := "proved"
	for _, f := range failures {
		if f.Status == "refuted" {
			status = "refuted"
			break
		}
		status = "unknown"
	}
	return FuncResult{
		Fact:     "verify",
		Func:     fn.ID,
		Status:   status,
		Checks:   len(plan.vcs),
		Failures: failures,
		MS:       time.Since(t0).Milliseconds(),
	}, nil
}

func checkVCsWithZ3(z3Path string, timeoutMS int, plan *funcPlan) ([]CheckFailure, error) {
	cmd := exec.Command(z3Path, "-in", fmt.Sprintf("-t:%d", timeoutMS))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	r := bufio.NewReader(stdout)
	if _, err := io.WriteString(stdin, plan.prelude); err != nil {
		_ = cmd.Process.Kill()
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
		if _, err := io.WriteString(stdin, q.String()); err != nil {
			_ = cmd.Process.Kill()
			return nil, fmt.Errorf("z3 write: %w (%s)", err, stderr.String())
		}
		line, err := readNonEmptyLine(r)
		if err != nil {
			_ = cmd.Process.Kill()
			return nil, fmt.Errorf("z3 read: %w (%s)", err, stderr.String())
		}
		ans := strings.TrimSpace(line)
		if strings.HasPrefix(ans, "(error") {
			_ = cmd.Process.Kill()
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
				if _, err := fmt.Fprintf(stdin, "(get-value (%s))\n", strings.Join(names, " ")); err != nil {
					_ = cmd.Process.Kill()
					return nil, err
				}
				sexp, err := readSexp(r)
				if err != nil {
					_ = cmd.Process.Kill()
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
				Status: "unknown",
			})
		}
		if _, err := io.WriteString(stdin, "(pop 1)\n"); err != nil {
			_ = cmd.Process.Kill()
			return nil, err
		}
	}
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("z3 exited with %w: %s", err, stderr.String())
	}
	return failures, nil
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
