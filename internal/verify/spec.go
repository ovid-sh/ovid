// Package verify is a PoC deductive formal verifier for Ovid functions,
// translating comment-based contracts (@requires, @ensures, @invariant,
// @assert) and function bodies into SMT-LIB2 verification conditions for Z3.
package verify

import (
	"fmt"
	"strings"

	"ovid/internal/ir"
	"ovid/internal/module"
	"ovid/internal/syntax"
)

// FuncSpec holds the extracted contracts for one Ovid function.
type FuncSpec struct {
	Requires []*SpecExpr
	Ensures  []*SpecExpr
}

// StmtSpec holds loop invariants or assertions attached to one statement node.
type StmtSpec struct {
	Invariants []*SpecExpr
	Asserts    []*SpecExpr
}

// SpecExpr is a parsed specification expression along with its source text and line.
type SpecExpr struct {
	Raw  string
	File string
	Line int
	Node *ir.Node
}

// ModuleSpecs holds all extracted specs for a module, keyed by Func and Node pointer.
type ModuleSpecs struct {
	Funcs map[*ir.Func]*FuncSpec
	Stmts map[*ir.Node]*StmtSpec
}

// ExtractModuleSpecs extracts @requires, @ensures, @invariant, and @assert
// annotations from comments across all module and shipped std files.
func ExtractModuleSpecs(m *module.Module) (*ModuleSpecs, error) {
	ms := &ModuleSpecs{
		Funcs: map[*ir.Func]*FuncSpec{},
		Stmts: map[*ir.Node]*StmtSpec{},
	}
	for pi := range m.Prog.Packages {
		pkg := &m.Prog.Packages[pi]
		for fi := range pkg.Funcs {
			fn := &pkg.Funcs[fi]
			if fn.Span.File < 0 || fn.Span.File >= len(m.Files) {
				continue
			}
			f := m.Files[fn.Span.File]
			fs := &FuncSpec{}
			lines := commentLinesAbove(f, fn.Span.Off)
			for _, ln := range lines {
				switch {
				case strings.HasPrefix(ln.text, "@requires "):
					raw := strings.TrimSpace(strings.TrimPrefix(ln.text, "@requires "))
					n, err := parseSpecExpr(pkg, raw)
					if err != nil {
						return nil, fmt.Errorf("%s:%d: @requires %q: %w", f.Path, ln.line, raw, err)
					}
					fs.Requires = append(fs.Requires, &SpecExpr{Raw: raw, File: f.Path, Line: ln.line, Node: n})
				case strings.HasPrefix(ln.text, "@ensures "):
					raw := strings.TrimSpace(strings.TrimPrefix(ln.text, "@ensures "))
					n, err := parseSpecExpr(pkg, raw)
					if err != nil {
						return nil, fmt.Errorf("%s:%d: @ensures %q: %w", f.Path, ln.line, raw, err)
					}
					fs.Ensures = append(fs.Ensures, &SpecExpr{Raw: raw, File: f.Path, Line: ln.line, Node: n})
				}
			}
			ms.Funcs[fn] = fs
			if err := extractStmtSpecs(m, pkg, fn.Body, ms); err != nil {
				return nil, err
			}
		}
	}
	return ms, nil
}

func extractStmtSpecs(m *module.Module, pkg *ir.Package, stmts []*ir.Node, ms *ModuleSpecs) error {
	for _, s := range stmts {
		if s == nil {
			continue
		}
		if s.Span.File >= 0 && s.Span.File < len(m.Files) {
			f := m.Files[s.Span.File]
			ss := &StmtSpec{}
			for _, ln := range commentLinesAbove(f, s.Span.Off) {
				switch {
				case s.Op == "while" && strings.HasPrefix(ln.text, "@invariant "):
					raw := strings.TrimSpace(strings.TrimPrefix(ln.text, "@invariant "))
					n, err := parseSpecExpr(pkg, raw)
					if err != nil {
						return fmt.Errorf("%s:%d: @invariant %q: %w", f.Path, ln.line, raw, err)
					}
					ss.Invariants = append(ss.Invariants, &SpecExpr{Raw: raw, File: f.Path, Line: ln.line, Node: n})
				case strings.HasPrefix(ln.text, "@assert "):
					raw := strings.TrimSpace(strings.TrimPrefix(ln.text, "@assert "))
					n, err := parseSpecExpr(pkg, raw)
					if err != nil {
						return fmt.Errorf("%s:%d: @assert %q: %w", f.Path, ln.line, raw, err)
					}
					ss.Asserts = append(ss.Asserts, &SpecExpr{Raw: raw, File: f.Path, Line: ln.line, Node: n})
				}
			}
			if s.Op == "while" {
				for _, ln := range leadingBodyComments(f, s) {
					if strings.HasPrefix(ln.text, "@invariant ") {
						raw := strings.TrimSpace(strings.TrimPrefix(ln.text, "@invariant "))
						n, err := parseSpecExpr(pkg, raw)
						if err != nil {
							return fmt.Errorf("%s:%d: @invariant %q: %w", f.Path, ln.line, raw, err)
						}
						ss.Invariants = append(ss.Invariants, &SpecExpr{Raw: raw, File: f.Path, Line: ln.line, Node: n})
					}
				}
			}
			if len(ss.Invariants) > 0 || len(ss.Asserts) > 0 {
				ms.Stmts[s] = ss
			}
		}
		if err := extractStmtSpecs(m, pkg, s.Then, ms); err != nil {
			return err
		}
		if err := extractStmtSpecs(m, pkg, s.Else, ms); err != nil {
			return err
		}
		if err := extractStmtSpecs(m, pkg, s.Body, ms); err != nil {
			return err
		}
	}
	return nil
}

type commentLine struct {
	line int
	text string
}

func commentLinesAbove(f *module.File, off int) []commentLine {
	if off <= 0 || off > len(f.Src) {
		return nil
	}
	start := module.DocStart(f.Src, off)
	if start >= off {
		return nil
	}
	var out []commentLine
	pos := start
	for pos < off {
		nl := pos
		for nl < off && f.Src[nl] != '\n' {
			nl++
		}
		ln := strings.TrimSpace(string(f.Src[pos:nl]))
		if strings.HasPrefix(ln, "//") {
			txt := strings.TrimSpace(strings.TrimPrefix(ln, "//"))
			out = append(out, commentLine{line: f.Pos(pos).Line, text: txt})
		}
		pos = nl + 1
	}
	return out
}

// leadingBodyComments collects // lines right after a while's '{' before its first statement.
func leadingBodyComments(f *module.File, s *ir.Node) []commentLine {
	lo := s.Span.Off
	hi := s.Span.End
	if s.Cond != nil && s.Cond.Span.End > lo {
		lo = s.Cond.Span.End
	}
	for _, b := range s.Body {
		if b != nil {
			hi = b.Span.Off
			break
		}
	}
	if lo < 0 || hi > len(f.Src) || lo >= hi {
		return nil
	}
	brace := strings.IndexByte(string(f.Src[lo:hi]), '{')
	if brace < 0 {
		return nil
	}
	pos := lo + brace + 1
	var out []commentLine
	for pos < hi {
		nl := pos
		for nl < hi && f.Src[nl] != '\n' {
			nl++
		}
		ln := strings.TrimSpace(string(f.Src[pos:nl]))
		if strings.HasPrefix(ln, "//") {
			txt := strings.TrimSpace(strings.TrimPrefix(ln, "//"))
			out = append(out, commentLine{line: f.Pos(pos).Line, text: txt})
		}
		pos = nl + 1
	}
	return out
}

func parseSpecExpr(pkg *ir.Package, expr string) (*ir.Node, error) {
	var b strings.Builder
	b.WriteString("package _spec\n")
	for _, im := range pkg.Imports {
		b.WriteString("import ")
		b.WriteString(im.Path)
		b.WriteByte('\n')
	}
	b.WriteString("func _() bool {\n  return ")
	b.WriteString(expr)
	b.WriteString("\n}\n")
	parsed, err := syntax.ParseFile(0, []byte(b.String()))
	if err != nil {
		return nil, err
	}
	if len(parsed.Funcs) != 1 || len(parsed.Funcs[0].Body) != 1 || parsed.Funcs[0].Body[0].Val == nil {
		return nil, fmt.Errorf("invalid spec expression")
	}
	return parsed.Funcs[0].Body[0].Val, nil
}
