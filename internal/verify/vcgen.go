package verify

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"ovid/internal/ir"
	"ovid/internal/module"
)

const (
	i64MinStr = "(- 9223372036854775808)"
	i64MaxStr = "9223372036854775807"
)

type bytesVal struct {
	arr string
	off string
	len string
}

type symVal struct {
	typ string // "i64", "bool", "bytes"
	smt string // scalar SMT expression ("i64" or "bool")
	b   bytesVal
}

type watchVar struct {
	label string
	smt   string
}

// vc represents one proof obligation: under pc, cond must hold.
type vc struct {
	kind   string // "overflow", "div_zero", "bounds", "requires", "ensures", "invariant_init", "invariant_step", "assert"
	stmtID string
	file   string
	line   int
	source string
	detail string
	pc     []string
	cond   string
	watch  []watchVar
}

type symState struct {
	vars       map[string]symVal
	pc         []string
	terminated bool
	broke      bool
	continued  bool
	returned   bool
}

func (s *symState) clone() *symState {
	cp := &symState{
		vars:       make(map[string]symVal, len(s.vars)),
		pc:         append([]string(nil), s.pc...),
		terminated: s.terminated,
		broke:      s.broke,
		continued:  s.continued,
		returned:   s.returned,
	}
	for k, v := range s.vars {
		cp.vars[k] = v
	}
	return cp
}

type funcKey struct {
	pkg  string
	name string
}

type vcgen struct {
	mod      *module.Module
	specs    *ModuleSpecs
	pkg      *ir.Package
	fn       *ir.Func
	pkgs     map[string]*ir.Package
	funcs    map[funcKey]*ir.Func
	decls    strings.Builder
	vcs      []vc
	paramEnv map[string]symVal
	watch    []watchVar
	seq      int
	curStmt  *ir.Node
	skip     string
}

type funcPlan struct {
	skipReason string
	prelude    string
	vcs        []vc
}

func buildFuncPlan(m *module.Module, ms *ModuleSpecs, pkg *ir.Package, fn *ir.Func) *funcPlan {
	v := &vcgen{
		mod:      m,
		specs:    ms,
		pkg:      pkg,
		fn:       fn,
		pkgs:     map[string]*ir.Package{},
		funcs:    map[funcKey]*ir.Func{},
		paramEnv: map[string]symVal{},
	}
	for pi := range m.Prog.Packages {
		p := &m.Prog.Packages[pi]
		v.pkgs[p.Path] = p
		for fi := range p.Funcs {
			f := &p.Funcs[fi]
			k := funcKey{p.Path, f.Name}
			if _, exists := v.funcs[k]; !exists {
				v.funcs[k] = f
			}
		}
	}
	if reason := v.checkSupported(); reason != "" {
		return &funcPlan{skipReason: reason}
	}

	v.writePrelude()

	st := &symState{vars: map[string]symVal{}}
	for _, pa := range fn.Params {
		sv := v.freshSym(pa.Name, pa.Type, &st.pc)
		st.vars[pa.Name] = sv
		v.paramEnv[pa.Name] = sv
		v.recordWatch(pa.Name, sv)
	}
	if fs := ms.Funcs[fn]; fs != nil {
		for _, req := range fs.Requires {
			cond, ok := v.evalBool(req.Node, st, false)
			if !ok {
				return &funcPlan{skipReason: v.skip}
			}
			st.pc = append(st.pc, cond)
		}
	}

	out, breaks, conts, ok := v.execStmts(fn.Body, st)
	if !ok {
		return &funcPlan{skipReason: v.skip}
	}
	_ = out
	_ = breaks
	_ = conts

	return &funcPlan{
		prelude: v.decls.String(),
		vcs:     v.vcs,
	}
}

func (v *vcgen) checkSupported() string {
	for _, pa := range v.fn.Params {
		if !isSupportedType(pa.Type) {
			return "pointer/struct parameter: " + pa.Type
		}
	}
	if !isSupportedType(v.fn.Result) {
		return "pointer/struct return: " + v.fn.Result
	}
	if v.fn.Result2 != "" && !isSupportedType(v.fn.Result2) {
		return "pointer/struct second return: " + v.fn.Result2
	}
	var reason string
	checkNode := func(n *ir.Node) {
		if n == nil || reason != "" {
			return
		}
		switch n.Op {
		case "var", "var2":
			if !isSupportedType(n.Type) {
				reason = "pointer/struct local: " + n.Type
				return
			}
			if n.Two != nil && n.Two.Type != "" && !isSupportedType(n.Two.Type) {
				reason = "pointer/struct local: " + n.Two.Type
				return
			}
		case "field", "setfield":
			reason = "struct field access"
		case "load8", "load16", "load32", "load64", "store8", "store16", "store32", "store64":
			reason = "raw memory " + n.Op
		case "syscall":
			reason = "syscall"
		case "bytes", "ptr", "strptr", "strlen", "sizeof", "bswap16", "bswap32", "bswap64", "cast":
			reason = "low-level builtin: " + n.Op
		case "ushr", "umulhi", "udiv", "urem":
			reason = "unsigned builtin: " + n.Op
		case "or", "xor", "bnot":
			reason = "bitwise op: " + n.Op
		case "shl", "shr":
			if _, ok := foldConstInt(n, v.pkgs, v.pkg); !ok {
				if n.Op == "shr" {
					if c, ok := foldConstInt(n.Right, v.pkgs, v.pkg); ok && c >= 0 && c <= 62 {
						return
					}
				}
				reason = "bitwise shift: " + n.Op
			}
		case "and":
			if _, ok := foldConstInt(n, v.pkgs, v.pkg); !ok {
				if _, ok := pow2Mask(n.Right, v.pkgs, v.pkg); !ok {
					reason = "bitwise and"
				}
			}
		case "call":
			calleePkg := n.Pkg
			if calleePkg == "" {
				calleePkg = v.pkg.Path
			}
			cf := v.funcs[funcKey{calleePkg, n.Func}]
			if cf == nil {
				reason = "unknown callee: " + calleePkg + "." + n.Func
				return
			}
			for _, pa := range cf.Params {
				if !isSupportedType(pa.Type) {
					reason = "callee takes pointer/struct: " + calleePkg + "." + n.Func
					return
				}
			}
			if !isSupportedType(cf.Result) {
				reason = "callee returns pointer/struct: " + calleePkg + "." + n.Func
				return
			}
		}
	}
	for _, s := range v.fn.Body {
		if s != nil {
			s.Walk(checkNode)
		}
		if reason != "" {
			return reason
		}
	}
	return ""
}

func isSupportedType(t string) bool {
	return t == "i64" || t == "bool" || t == "bytes"
}

func (v *vcgen) writePrelude() {
	v.decls.WriteString("(set-option :produce-models true)\n")
	v.decls.WriteString("(define-fun ovid_in_i64 ((x Int)) Bool (and (>= x " + i64MinStr + ") (<= x " + i64MaxStr + ")))\n")
	v.decls.WriteString("(define-fun ovid_div ((a Int) (b Int)) Int (ite (>= a 0) (ite (> b 0) (div a b) (- (div a (- b)))) (ite (> b 0) (- (div (- a) b)) (div (- a) (- b)))))\n")
	v.decls.WriteString("(define-fun ovid_mod ((a Int) (b Int)) Int (- a (* (ovid_div a b) b)))\n")
	v.decls.WriteString("(define-fun ovid_u64 ((x Int)) Int (ite (< x 0) (+ x 18446744073709551616) x))\n")
	v.decls.WriteString("(define-fun ovid_wrap_i64 ((x Int)) Int (- (mod (+ x 9223372036854775808) 18446744073709551616) 9223372036854775808))\n")
}

func (v *vcgen) nextID() int {
	v.seq++
	return v.seq
}

func sanitizeSMT(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func (v *vcgen) freshSym(hint, typ string, pc *[]string) symVal {
	id := v.nextID()
	base := fmt.Sprintf("v_%s_%d", sanitizeSMT(hint), id)
	switch typ {
	case "i64":
		fmt.Fprintf(&v.decls, "(declare-const %s Int)\n", base)
		*pc = append(*pc, fmt.Sprintf("(ovid_in_i64 %s)", base))
		return symVal{typ: "i64", smt: base}
	case "bool":
		fmt.Fprintf(&v.decls, "(declare-const %s Bool)\n", base)
		return symVal{typ: "bool", smt: base}
	case "bytes":
		arr := base + "_arr"
		ln := base + "_len"
		fmt.Fprintf(&v.decls, "(declare-const %s (Array Int Int))\n", arr)
		fmt.Fprintf(&v.decls, "(declare-const %s Int)\n", ln)
		*pc = append(*pc, fmt.Sprintf("(>= %s 0)", ln), fmt.Sprintf("(<= %s %s)", ln, i64MaxStr))
		return symVal{typ: "bytes", b: bytesVal{arr: arr, off: "0", len: ln}}
	default:
		v.skip = "unsupported type: " + typ
		return symVal{}
	}
}

func (v *vcgen) recordWatch(label string, sv symVal) {
	switch sv.typ {
	case "i64", "bool":
		v.watch = append(v.watch, watchVar{label: label, smt: sv.smt})
	case "bytes":
		v.watch = append(v.watch, watchVar{label: "len(" + label + ")", smt: sv.b.len})
	}
}

func (v *vcgen) addVC(kind, detail string, st *symState, cond string, extraWatch ...watchVar) {
	w := append([]watchVar(nil), v.watch...)
	w = append(w, extraWatch...)
	var stmtID, file, src string
	var line int
	if v.curStmt != nil {
		stmtID = v.curStmt.ID
		if v.curStmt.Span.File >= 0 && v.curStmt.Span.File < len(v.mod.Files) {
			f := v.mod.Files[v.curStmt.Span.File]
			var a module.Pos
			file, a, _, src = v.mod.Where(v.curStmt.Span)
			_ = f
			line = a.Line
		}
	}
	v.vcs = append(v.vcs, vc{
		kind:   kind,
		stmtID: stmtID,
		file:   file,
		line:   line,
		source: src,
		detail: detail,
		pc:     append([]string(nil), st.pc...),
		cond:   cond,
		watch:  w,
	})
}

func (v *vcgen) addSpecVC(kind string, se *SpecExpr, detail string, st *symState, cond string) {
	w := append([]watchVar(nil), v.watch...)
	var stmtID string
	if v.curStmt != nil {
		stmtID = v.curStmt.ID
	}
	v.vcs = append(v.vcs, vc{
		kind:   kind,
		stmtID: stmtID,
		file:   se.File,
		line:   se.Line,
		source: se.Raw,
		detail: detail,
		pc:     append([]string(nil), st.pc...),
		cond:   cond,
		watch:  w,
	})
}

func smtInt(n int64) string {
	if n < 0 {
		if n == math.MinInt64 {
			return i64MinStr
		}
		return fmt.Sprintf("(- %d)", -n)
	}
	return strconv.FormatInt(n, 10)
}

func (v *vcgen) lookupConst(pkgPath, name string) (int64, bool) {
	if pkgPath == "" {
		pkgPath = v.pkg.Path
	}
	p := v.pkgs[pkgPath]
	if p == nil {
		return 0, false
	}
	for _, cn := range p.Consts {
		if cn.Name == name && !cn.Table {
			return cn.Value, true
		}
	}
	return 0, false
}

func (v *vcgen) lookupTable(pkgPath, name string) ([]int64, bool) {
	if pkgPath == "" {
		pkgPath = v.pkg.Path
	}
	p := v.pkgs[pkgPath]
	if p == nil {
		return nil, false
	}
	for _, cn := range p.Consts {
		if cn.Name == name && cn.Table {
			return cn.Values, true
		}
	}
	return nil, false
}

func foldConstInt(n *ir.Node, pkgs map[string]*ir.Package, curPkg *ir.Package) (int64, bool) {
	if n == nil {
		return 0, false
	}
	switch n.Op {
	case "int":
		return n.Int, true
	case "name":
		pkgPath := n.Pkg
		if pkgPath == "" && curPkg != nil {
			pkgPath = curPkg.Path
		}
		if p := pkgs[pkgPath]; p != nil {
			for _, cn := range p.Consts {
				if cn.Name == n.Name && !cn.Table {
					return cn.Value, true
				}
			}
		}
		return 0, false
	case "shl", "shr", "ushr", "and", "or", "xor":
		l, ok1 := foldConstInt(n.Left, pkgs, curPkg)
		r, ok2 := foldConstInt(n.Right, pkgs, curPkg)
		if !ok1 || !ok2 {
			return 0, false
		}
		switch n.Op {
		case "shl":
			return int64(uint64(l) << uint(r&63)), true
		case "shr":
			return l >> uint(r&63), true
		case "ushr":
			return int64(uint64(l) >> uint(r&63)), true
		case "and":
			return l & r, true
		case "or":
			return l | r, true
		case "xor":
			return l ^ r, true
		}
	}
	return 0, false
}

func pow2Mask(n *ir.Node, pkgs map[string]*ir.Package, curPkg *ir.Package) (int64, bool) {
	v, ok := foldConstInt(n, pkgs, curPkg)
	if !ok || v <= 0 {
		return 0, false
	}
	uv := uint64(v)
	if (uv & (uv + 1)) != 0 {
		return 0, false
	}
	if uv >= (1 << 62) {
		return 0, false
	}
	return int64(uv + 1), true
}

func (v *vcgen) execStmts(stmts []*ir.Node, st *symState) (out *symState, breaks []*symState, continues []*symState, ok bool) {
	cur := st.clone()
	for _, s := range stmts {
		if s == nil {
			continue
		}
		if cur.terminated {
			break
		}
		v.curStmt = s
		if ss := v.specs.Stmts[s]; ss != nil && len(ss.Asserts) > 0 {
			for _, asrt := range ss.Asserts {
				cond, ok := v.evalBool(asrt.Node, cur, false)
				if !ok {
					return nil, nil, nil, false
				}
				v.addSpecVC("assert", asrt, "assertion @assert "+asrt.Raw, cur, cond)
				cur.pc = append(cur.pc, cond)
			}
		}
		switch s.Op {
		case "var":
			var sv symVal
			if s.Val != nil {
				sv, ok = v.evalExpr(s.Val, cur, true)
				if !ok {
					return nil, nil, nil, false
				}
			} else {
				sv = v.zeroVal(s.Type, cur)
			}
			cur.vars[s.Name] = sv
			v.recordWatch(s.Name, sv)

		case "var2":
			r1, r2, ok := v.evalCall2(s.Val, cur)
			if !ok {
				return nil, nil, nil, false
			}
			if s.Name != "_" {
				cur.vars[s.Name] = r1
				v.recordWatch(s.Name, r1)
			}
			if s.Two != nil && s.Two.Name != "_" {
				cur.vars[s.Two.Name] = r2
				v.recordWatch(s.Two.Name, r2)
			}

		case "assign":
			sv, ok := v.evalExpr(s.Val, cur, true)
			if !ok {
				return nil, nil, nil, false
			}
			cur.vars[s.Name] = sv
			v.recordWatch(s.Name, sv)

		case "assign2":
			r1, r2, ok := v.evalCall2(s.Val, cur)
			if !ok {
				return nil, nil, nil, false
			}
			if s.Name != "_" {
				cur.vars[s.Name] = r1
				v.recordWatch(s.Name, r1)
			}
			if s.Two != nil && s.Two.Name != "_" {
				cur.vars[s.Two.Name] = r2
				v.recordWatch(s.Two.Name, r2)
			}

		case "setbyte":
			if s.Base == nil || s.Base.Base == nil {
				v.skip = "malformed setbyte"
				return nil, nil, nil, false
			}
			bval, ok := v.evalExpr(s.Base.Base, cur, true)
			if !ok || bval.typ != "bytes" {
				if v.skip == "" {
					v.skip = "non-bytes setbyte"
				}
				return nil, nil, nil, false
			}
			idx, ok := v.evalInt(s.Base.Arg, cur, true)
			if !ok {
				return nil, nil, nil, false
			}
			v.addVC("bounds", "index out of bounds in byte write", cur,
				fmt.Sprintf("(and (>= %s 0) (< %s %s))", idx, idx, bval.b.len),
				watchVar{label: "index", smt: idx},
				watchVar{label: "len", smt: bval.b.len},
			)
			val, ok := v.evalInt(s.Val, cur, true)
			if !ok {
				return nil, nil, nil, false
			}
			newArr := fmt.Sprintf("arr_%d", v.nextID())
			fmt.Fprintf(&v.decls, "(define-fun %s () (Array Int Int) (store %s (+ %s %s) (mod %s 256)))\n",
				newArr, bval.b.arr, bval.b.off, idx, val)
			if s.Base.Base.Op == "name" && s.Base.Base.Pkg == "" {
				cur.vars[s.Base.Base.Name] = symVal{
					typ: "bytes",
					b:   bytesVal{arr: newArr, off: bval.b.off, len: bval.b.len},
				}
			}

		case "expr":
			if s.Val != nil {
				if _, ok := v.evalExpr(s.Val, cur, true); !ok {
					return nil, nil, nil, false
				}
			}

		case "break":
			cur.terminated = true
			cur.broke = true
			breaks = append(breaks, cur.clone())

		case "continue":
			cur.terminated = true
			cur.continued = true
			continues = append(continues, cur.clone())

		case "return":
			if err := v.execReturn(s, cur); err != nil {
				return nil, nil, nil, false
			}
			cur.terminated = true
			cur.returned = true

		case "if":
			cnd, ok := v.evalBool(s.Cond, cur, true)
			if !ok {
				return nil, nil, nil, false
			}
			preVars := make(map[string]symVal, len(cur.vars))
			for k, val := range cur.vars {
				preVars[k] = val
			}
			prePCLen := len(cur.pc)

			tIn := cur.clone()
			tIn.pc = append(tIn.pc, cnd)
			tOut, tBr, tCn, ok := v.execStmts(s.Then, tIn)
			if !ok {
				return nil, nil, nil, false
			}
			breaks = append(breaks, tBr...)
			continues = append(continues, tCn...)

			eIn := cur.clone()
			eIn.pc = append(eIn.pc, fmt.Sprintf("(not %s)", cnd))
			var eOut *symState
			var eBr, eCn []*symState
			if len(s.Else) > 0 {
				eOut, eBr, eCn, ok = v.execStmts(s.Else, eIn)
				if !ok {
					return nil, nil, nil, false
				}
				breaks = append(breaks, eBr...)
				continues = append(continues, eCn...)
			} else {
				eOut = eIn
			}

			switch {
			case tOut == nil && eOut == nil:
				cur.terminated = true
			case tOut == nil:
				cur = filterOuterVars(eOut, preVars)
			case eOut == nil:
				cur = filterOuterVars(tOut, preVars)
			default:
				cur = v.mergeStates(preVars, cur.pc, prePCLen, cnd, tOut, eOut)
			}

		case "while":
			nextState, ok := v.execWhile(s, cur)
			if !ok {
				return nil, nil, nil, false
			}
			cur = nextState

		default:
			v.skip = "unsupported statement: " + s.Op
			return nil, nil, nil, false
		}
	}
	if cur.terminated {
		return nil, breaks, continues, true
	}
	return cur, breaks, continues, true
}

func filterOuterVars(s *symState, preVars map[string]symVal) *symState {
	cp := s.clone()
	for k := range cp.vars {
		if _, ok := preVars[k]; !ok {
			delete(cp.vars, k)
		}
	}
	return cp
}

func (v *vcgen) mergeStates(preVars map[string]symVal, basePC []string, prePCLen int, cnd string, tOut, eOut *symState) *symState {
	out := &symState{
		vars: make(map[string]symVal, len(preVars)),
		pc:   append([]string(nil), basePC...),
	}
	// Preserve branch-local extra facts (e.g. byte range bounds learned in one arm) guarded by cnd.
	tExtra := tOut.pc[prePCLen+1:]
	eExtra := eOut.pc[prePCLen+1:]
	if len(tExtra) > 0 || len(eExtra) > 0 {
		tConj := "true"
		if len(tExtra) > 0 {
			tConj = andAll(tExtra)
		}
		eConj := "true"
		if len(eExtra) > 0 {
			eConj = andAll(eExtra)
		}
		out.pc = append(out.pc, fmt.Sprintf("(ite %s %s %s)", cnd, tConj, eConj))
	}
	for k, prev := range preVars {
		tv := tOut.vars[k]
		ev := eOut.vars[k]
		if equalSymVal(tv, ev) {
			out.vars[k] = tv
			continue
		}
		switch prev.typ {
		case "i64", "bool":
			out.vars[k] = symVal{typ: prev.typ, smt: fmt.Sprintf("(ite %s %s %s)", cnd, tv.smt, ev.smt)}
		case "bytes":
			out.vars[k] = symVal{
				typ: "bytes",
				b: bytesVal{
					arr: fmt.Sprintf("(ite %s %s %s)", cnd, tv.b.arr, ev.b.arr),
					off: fmt.Sprintf("(ite %s %s %s)", cnd, tv.b.off, ev.b.off),
					len: fmt.Sprintf("(ite %s %s %s)", cnd, tv.b.len, ev.b.len),
				},
			}
		}
	}
	return out
}

func equalSymVal(a, b symVal) bool {
	if a.typ != b.typ {
		return false
	}
	if a.typ == "bytes" {
		return a.b == b.b
	}
	return a.smt == b.smt
}

func (v *vcgen) zeroVal(typ string, st *symState) symVal {
	switch typ {
	case "i64":
		return symVal{typ: "i64", smt: "0"}
	case "bool":
		return symVal{typ: "bool", smt: "false"}
	case "bytes":
		arr := fmt.Sprintf("empty_arr_%d", v.nextID())
		fmt.Fprintf(&v.decls, "(declare-const %s (Array Int Int))\n", arr)
		return symVal{typ: "bytes", b: bytesVal{arr: arr, off: "0", len: "0"}}
	default:
		v.skip = "unsupported zero type: " + typ
		return symVal{}
	}
}

func (v *vcgen) execReturn(s *ir.Node, st *symState) error {
	fs := v.specs.Funcs[v.fn]
	if s.Val == nil {
		return nil
	}
	if s.Val2 != nil {
		r1, ok := v.evalExpr(s.Val, st, true)
		if !ok {
			return fmt.Errorf("skip")
		}
		r2, ok := v.evalExpr(s.Val2, st, true)
		if !ok {
			return fmt.Errorf("skip")
		}
		if fs != nil && len(fs.Ensures) > 0 {
			return v.checkEnsures(fs, st, r1, &r2)
		}
		return nil
	}
	if v.fn.Result2 != "" {
		// Forwarded two-result return: return Callee(...)
		r1, r2, ok := v.evalCall2(s.Val, st)
		if !ok {
			return fmt.Errorf("skip")
		}
		if fs != nil && len(fs.Ensures) > 0 {
			return v.checkEnsures(fs, st, r1, &r2)
		}
		return nil
	}
	r1, ok := v.evalExpr(s.Val, st, true)
	if !ok {
		return fmt.Errorf("skip")
	}
	if fs != nil && len(fs.Ensures) > 0 {
		return v.checkEnsures(fs, st, r1, nil)
	}
	return nil
}

func (v *vcgen) checkEnsures(fs *FuncSpec, st *symState, res symVal, errRes *symVal) error {
	specState := &symState{
		vars: make(map[string]symVal, len(v.paramEnv)+2),
		pc:   append([]string(nil), st.pc...),
	}
	for k, val := range v.paramEnv {
		specState.vars[k] = val
	}
	specState.vars["result"] = res
	if errRes != nil {
		specState.vars["err"] = *errRes
	}
	savedWatch := v.watch
	v.recordWatch("result", res)
	if errRes != nil {
		v.recordWatch("err", *errRes)
	}
	defer func() { v.watch = savedWatch }()

	for _, ens := range fs.Ensures {
		cond, ok := v.evalBool(ens.Node, specState, false)
		if !ok {
			return fmt.Errorf("skip")
		}
		v.addSpecVC("ensures", ens, "postcondition @ensures "+ens.Raw, specState, cond)
	}
	return nil
}

func (v *vcgen) execWhile(s *ir.Node, st *symState) (*symState, bool) {
	var invs []*SpecExpr
	if ss := v.specs.Stmts[s]; ss != nil {
		invs = ss.Invariants
	}

	// 1. Initiation: invariants must hold on entry.
	for _, inv := range invs {
		cond, ok := v.evalBool(inv.Node, st, false)
		if !ok {
			return nil, false
		}
		v.addSpecVC("invariant_init", inv, "loop invariant on entry: "+inv.Raw, st, cond)
	}

	// Collect outer locals modified inside the loop body.
	modNames := collectModVars(s.Body, st.vars)

	// 2. Consecution (inductive step): havoc modified vars, assume invariants.
	stepState := st.clone()
	stepWatchSaved := v.watch
	for _, name := range modNames {
		oldVal := st.vars[name]
		hv := v.freshSym("loop_"+name, oldVal.typ, &stepState.pc)
		stepState.vars[name] = hv
		v.recordWatch(name, hv)
	}
	for _, inv := range invs {
		cond, ok := v.evalBool(inv.Node, stepState, false)
		if !ok {
			v.watch = stepWatchSaved
			return nil, false
		}
		stepState.pc = append(stepState.pc, cond)
	}
	v.curStmt = s
	condSMT, ok := v.evalBool(s.Cond, stepState, true)
	if !ok {
		v.watch = stepWatchSaved
		return nil, false
	}
	bodyIn := stepState.clone()
	bodyIn.pc = append(bodyIn.pc, condSMT)
	bodyOut, breaks, conts, ok := v.execStmts(s.Body, bodyIn)
	if !ok {
		v.watch = stepWatchSaved
		return nil, false
	}
	var stepExits []*symState
	if bodyOut != nil {
		stepExits = append(stepExits, filterOuterVars(bodyOut, st.vars))
	}
	for _, c := range conts {
		stepExits = append(stepExits, filterOuterVars(c, st.vars))
	}
	for _, ex := range stepExits {
		for _, inv := range invs {
			cond, ok := v.evalBool(inv.Node, ex, false)
			if !ok {
				v.watch = stepWatchSaved
				return nil, false
			}
			v.addSpecVC("invariant_step", inv, "loop invariant preserved: "+inv.Raw, ex, cond)
		}
	}
	v.watch = stepWatchSaved

	// 3. Post-loop state: fresh havoc of modified vars, assume invariants && !cond (or break states).
	postNormal := st.clone()
	for _, name := range modNames {
		oldVal := st.vars[name]
		hv := v.freshSym("post_"+name, oldVal.typ, &postNormal.pc)
		postNormal.vars[name] = hv
		v.recordWatch(name, hv)
	}
	for _, inv := range invs {
		cond, ok := v.evalBool(inv.Node, postNormal, false)
		if !ok {
			return nil, false
		}
		postNormal.pc = append(postNormal.pc, cond)
	}
	postCond, ok := v.evalBool(s.Cond, postNormal, false)
	if !ok {
		return nil, false
	}
	postNormal.pc = append(postNormal.pc, fmt.Sprintf("(not %s)", postCond))

	if len(breaks) == 0 {
		return postNormal, true
	}
	var allPost []*symState
	allPost = append(allPost, postNormal)
	for _, br := range breaks {
		allPost = append(allPost, filterOuterVars(br, st.vars))
	}
	return v.disjoinStates(st.vars, allPost), true
}

func (v *vcgen) disjoinStates(outer map[string]symVal, states []*symState) *symState {
	tag := fmt.Sprintf("loop_exit_%d", v.nextID())
	fmt.Fprintf(&v.decls, "(declare-const %s Int)\n", tag)
	out := &symState{
		vars: make(map[string]symVal, len(outer)),
		pc:   []string{fmt.Sprintf("(and (>= %s 0) (< %s %d))", tag, tag, len(states))},
	}
	var disjs []string
	for i, st := range states {
		disjs = append(disjs, fmt.Sprintf("(and (= %s %d) %s)", tag, i, andAll(st.pc)))
	}
	out.pc = append(out.pc, "(or "+strings.Join(disjs, " ")+")")
	for name, prev := range outer {
		curExpr := states[len(states)-1].vars[name]
		for i := len(states) - 2; i >= 0; i-- {
			si := states[i].vars[name]
			if equalSymVal(si, curExpr) {
				continue
			}
			cnd := fmt.Sprintf("(= %s %d)", tag, i)
			switch prev.typ {
			case "i64", "bool":
				curExpr = symVal{typ: prev.typ, smt: fmt.Sprintf("(ite %s %s %s)", cnd, si.smt, curExpr.smt)}
			case "bytes":
				curExpr = symVal{
					typ: "bytes",
					b: bytesVal{
						arr: fmt.Sprintf("(ite %s %s %s)", cnd, si.b.arr, curExpr.b.arr),
						off: fmt.Sprintf("(ite %s %s %s)", cnd, si.b.off, curExpr.b.off),
						len: fmt.Sprintf("(ite %s %s %s)", cnd, si.b.len, curExpr.b.len),
					},
				}
			}
		}
		out.vars[name] = curExpr
	}
	return out
}

func collectModVars(stmts []*ir.Node, outer map[string]symVal) []string {
	seen := map[string]bool{}
	var order []string
	var walk func(ss []*ir.Node, localShadow map[string]bool)
	walk = func(ss []*ir.Node, localShadow map[string]bool) {
		shadow := make(map[string]bool, len(localShadow))
		for k := range localShadow {
			shadow[k] = true
		}
		for _, s := range ss {
			if s == nil {
				continue
			}
			note := func(name string) {
				if name == "" || name == "_" || shadow[name] {
					return
				}
				if _, ok := outer[name]; !ok {
					return
				}
				if !seen[name] {
					seen[name] = true
					order = append(order, name)
				}
			}
			switch s.Op {
			case "var":
				shadow[s.Name] = true
			case "var2":
				shadow[s.Name] = true
				if s.Two != nil {
					shadow[s.Two.Name] = true
				}
			case "assign":
				note(s.Name)
			case "assign2":
				note(s.Name)
				if s.Two != nil {
					note(s.Two.Name)
				}
			case "setbyte":
				if s.Base != nil && s.Base.Base != nil && s.Base.Base.Op == "name" && s.Base.Base.Pkg == "" {
					note(s.Base.Base.Name)
				}
			}
			walk(s.Then, shadow)
			walk(s.Else, shadow)
			walk(s.Body, shadow)
		}
	}
	walk(stmts, nil)
	return order
}

func (v *vcgen) evalInt(n *ir.Node, st *symState, emitChecks bool) (string, bool) {
	sv, ok := v.evalExpr(n, st, emitChecks)
	if !ok {
		return "", false
	}
	if sv.typ != "i64" {
		v.skip = "expected i64 expr, got " + sv.typ
		return "", false
	}
	return sv.smt, true
}

func (v *vcgen) evalBool(n *ir.Node, st *symState, emitChecks bool) (string, bool) {
	sv, ok := v.evalExpr(n, st, emitChecks)
	if !ok {
		return "", false
	}
	if sv.typ != "bool" {
		v.skip = "expected bool expr, got " + sv.typ
		return "", false
	}
	return sv.smt, true
}

func (v *vcgen) evalExpr(n *ir.Node, st *symState, emitChecks bool) (symVal, bool) {
	if n == nil {
		v.skip = "nil expr"
		return symVal{}, false
	}
	switch n.Op {
	case "int":
		return symVal{typ: "i64", smt: smtInt(n.Int)}, true
	case "bool":
		if n.Bool {
			return symVal{typ: "bool", smt: "true"}, true
		}
		return symVal{typ: "bool", smt: "false"}, true
	case "str":
		arr := fmt.Sprintf("str_arr_%d", v.nextID())
		cur := fmt.Sprintf("base_%s", arr)
		fmt.Fprintf(&v.decls, "(declare-const %s (Array Int Int))\n", cur)
		for i := 0; i < len(n.Str); i++ {
			next := fmt.Sprintf("%s_%d", arr, i)
			fmt.Fprintf(&v.decls, "(define-fun %s () (Array Int Int) (store %s %d %d))\n",
				next, cur, i, int(n.Str[i]))
			cur = next
		}
		return symVal{typ: "bytes", b: bytesVal{arr: cur, off: "0", len: smtInt(int64(len(n.Str)))}}, true
	case "name":
		if n.Pkg != "" {
			if cval, ok := v.lookupConst(n.Pkg, n.Name); ok {
				return symVal{typ: "i64", smt: smtInt(cval)}, true
			}
			v.skip = "unknown pkg const: " + n.Pkg + "." + n.Name
			return symVal{}, false
		}
		if sv, ok := st.vars[n.Name]; ok {
			return sv, true
		}
		if cval, ok := v.lookupConst("", n.Name); ok {
			return symVal{typ: "i64", smt: smtInt(cval)}, true
		}
		v.skip = "unknown name: " + n.Name
		return symVal{}, false

	case "neg":
		a, ok := v.evalInt(n.Arg, st, emitChecks)
		if !ok {
			return symVal{}, false
		}
		res := fmt.Sprintf("(- %s)", a)
		if emitChecks {
			v.addVC("overflow", "signed i64 overflow on unary -", st,
				fmt.Sprintf("(ovid_in_i64 %s)", res),
				watchVar{label: "operand", smt: a})
		}
		return symVal{typ: "i64", smt: res}, true

	case "not":
		a, ok := v.evalBool(n.Arg, st, emitChecks)
		if !ok {
			return symVal{}, false
		}
		return symVal{typ: "bool", smt: fmt.Sprintf("(not %s)", a)}, true

	case "add", "sub", "mul":
		l, ok := v.evalInt(n.Left, st, emitChecks)
		if !ok {
			return symVal{}, false
		}
		r, ok := v.evalInt(n.Right, st, emitChecks)
		if !ok {
			return symVal{}, false
		}
		opSym := map[string]string{"add": "+", "sub": "-", "mul": "*"}[n.Op]
		res := fmt.Sprintf("(%s %s %s)", opSym, l, r)
		if emitChecks {
			v.addVC("overflow", fmt.Sprintf("signed i64 overflow on %s", opSym), st,
				fmt.Sprintf("(ovid_in_i64 %s)", res),
				watchVar{label: "lhs", smt: l},
				watchVar{label: "rhs", smt: r})
		}
		return symVal{typ: "i64", smt: res}, true

	case "wadd", "wsub", "wmul":
		l, ok := v.evalInt(n.Left, st, emitChecks)
		if !ok {
			return symVal{}, false
		}
		r, ok := v.evalInt(n.Right, st, emitChecks)
		if !ok {
			return symVal{}, false
		}
		opSym := map[string]string{"wadd": "+", "wsub": "-", "wmul": "*"}[n.Op]
		res := fmt.Sprintf("(ovid_wrap_i64 (%s %s %s))", opSym, l, r)
		return symVal{typ: "i64", smt: res}, true

	case "div", "mod":
		l, ok := v.evalInt(n.Left, st, emitChecks)
		if !ok {
			return symVal{}, false
		}
		r, ok := v.evalInt(n.Right, st, emitChecks)
		if !ok {
			return symVal{}, false
		}
		if emitChecks {
			v.addVC("div_zero", fmt.Sprintf("division by zero or MinInt64 / -1 on %s", n.Op), st,
				fmt.Sprintf("(and (not (= %s 0)) (not (and (= %s %s) (= %s (- 1)))))", r, l, i64MinStr, r),
				watchVar{label: "lhs", smt: l},
				watchVar{label: "rhs", smt: r})
		}
		fnName := "ovid_div"
		if n.Op == "mod" {
			fnName = "ovid_mod"
		}
		return symVal{typ: "i64", smt: fmt.Sprintf("(%s %s %s)", fnName, l, r)}, true

	case "shl", "shr", "ushr":
		if c, ok := foldConstInt(n, v.pkgs, v.pkg); ok {
			return symVal{typ: "i64", smt: smtInt(c)}, true
		}
		if n.Op == "shr" {
			if c, ok := foldConstInt(n.Right, v.pkgs, v.pkg); ok && c >= 0 && c <= 62 {
				l, ok := v.evalInt(n.Left, st, emitChecks)
				if !ok {
					return symVal{}, false
				}
				return symVal{typ: "i64", smt: fmt.Sprintf("(div %s %d)", l, int64(1)<<uint(c))}, true
			}
		}
		v.skip = "unsupported shift: " + n.Op
		return symVal{}, false

	case "and":
		if c, ok := foldConstInt(n, v.pkgs, v.pkg); ok {
			return symVal{typ: "i64", smt: smtInt(c)}, true
		}
		if m, ok := pow2Mask(n.Right, v.pkgs, v.pkg); ok {
			l, ok := v.evalInt(n.Left, st, emitChecks)
			if !ok {
				return symVal{}, false
			}
			return symVal{typ: "i64", smt: fmt.Sprintf("(mod %s %d)", l, m)}, true
		}
		v.skip = "unsupported bitwise and"
		return symVal{}, false

	case "eq", "ne", "lt", "le", "gt", "ge", "ult":
		l, ok := v.evalExpr(n.Left, st, emitChecks)
		if !ok {
			return symVal{}, false
		}
		r, ok := v.evalExpr(n.Right, st, emitChecks)
		if !ok {
			return symVal{}, false
		}
		switch n.Op {
		case "eq":
			return symVal{typ: "bool", smt: fmt.Sprintf("(= %s %s)", l.smt, r.smt)}, true
		case "ne":
			return symVal{typ: "bool", smt: fmt.Sprintf("(not (= %s %s))", l.smt, r.smt)}, true
		case "lt":
			return symVal{typ: "bool", smt: fmt.Sprintf("(< %s %s)", l.smt, r.smt)}, true
		case "le":
			return symVal{typ: "bool", smt: fmt.Sprintf("(<= %s %s)", l.smt, r.smt)}, true
		case "gt":
			return symVal{typ: "bool", smt: fmt.Sprintf("(> %s %s)", l.smt, r.smt)}, true
		case "ge":
			return symVal{typ: "bool", smt: fmt.Sprintf("(>= %s %s)", l.smt, r.smt)}, true
		case "ult":
			return symVal{typ: "bool", smt: fmt.Sprintf("(< (ovid_u64 %s) (ovid_u64 %s))", l.smt, r.smt)}, true
		}

	case "land":
		l, ok := v.evalBool(n.Left, st, emitChecks)
		if !ok {
			return symVal{}, false
		}
		rhsState := st.clone()
		rhsState.pc = append(rhsState.pc, l)
		r, ok := v.evalBool(n.Right, rhsState, emitChecks)
		if !ok {
			return symVal{}, false
		}
		return symVal{typ: "bool", smt: fmt.Sprintf("(and %s %s)", l, r)}, true

	case "lor":
		l, ok := v.evalBool(n.Left, st, emitChecks)
		if !ok {
			return symVal{}, false
		}
		rhsState := st.clone()
		rhsState.pc = append(rhsState.pc, fmt.Sprintf("(not %s)", l))
		r, ok := v.evalBool(n.Right, rhsState, emitChecks)
		if !ok {
			return symVal{}, false
		}
		return symVal{typ: "bool", smt: fmt.Sprintf("(or %s %s)", l, r)}, true

	case "len", "blen":
		if n.Op == "len" && n.Base != nil && n.Base.Op == "name" {
			if _, ok := st.vars[n.Base.Name]; !ok {
				if vals, ok := v.lookupTable(n.Pkg, n.Name); ok {
					return symVal{typ: "i64", smt: smtInt(int64(len(vals)))}, true
				}
			}
		}
		bv, ok := v.evalExpr(n.Base, st, emitChecks)
		if !ok || bv.typ != "bytes" {
			if v.skip == "" {
				v.skip = "len on non-bytes"
			}
			return symVal{}, false
		}
		return symVal{typ: "i64", smt: bv.b.len}, true

	case "index", "byte":
		if n.Op == "index" && n.Base != nil && n.Base.Op == "name" {
			if _, ok := st.vars[n.Base.Name]; !ok {
				if vals, ok := v.lookupTable(n.Pkg, n.Name); ok {
					idx, ok := v.evalInt(n.Arg, st, emitChecks)
					if !ok {
						return symVal{}, false
					}
					if emitChecks {
						v.addVC("bounds", "const table index out of bounds", st,
							fmt.Sprintf("(and (>= %s 0) (< %s %d))", idx, idx, len(vals)),
							watchVar{label: "index", smt: idx})
					}
					expr := "0"
					for i := len(vals) - 1; i >= 0; i-- {
						expr = fmt.Sprintf("(ite (= %s %d) %s %s)", idx, i, smtInt(vals[i]), expr)
					}
					return symVal{typ: "i64", smt: expr}, true
				}
			}
		}
		bv, ok := v.evalExpr(n.Base, st, emitChecks)
		if !ok || bv.typ != "bytes" {
			if v.skip == "" {
				v.skip = "index on non-bytes"
			}
			return symVal{}, false
		}
		idx, ok := v.evalInt(n.Arg, st, emitChecks)
		if !ok {
			return symVal{}, false
		}
		if emitChecks {
			v.addVC("bounds", "bytes index out of bounds", st,
				fmt.Sprintf("(and (>= %s 0) (< %s %s))", idx, idx, bv.b.len),
				watchVar{label: "index", smt: idx},
				watchVar{label: "len", smt: bv.b.len})
		}
		sel := fmt.Sprintf("(select %s (+ %s %s))", bv.b.arr, bv.b.off, idx)
		st.pc = append(st.pc, fmt.Sprintf("(and (>= %s 0) (<= %s 255))", sel, sel))
		return symVal{typ: "i64", smt: sel}, true

	case "slice":
		bv, ok := v.evalExpr(n.Base, st, emitChecks)
		if !ok || bv.typ != "bytes" {
			if v.skip == "" {
				v.skip = "slice on non-bytes"
			}
			return symVal{}, false
		}
		lo, ok := v.evalInt(n.Left, st, emitChecks)
		if !ok {
			return symVal{}, false
		}
		hi, ok := v.evalInt(n.Right, st, emitChecks)
		if !ok {
			return symVal{}, false
		}
		if emitChecks {
			v.addVC("bounds", "bytes slice bounds out of range", st,
				fmt.Sprintf("(and (>= %s 0) (<= %s %s) (<= %s %s))", lo, lo, hi, hi, bv.b.len),
				watchVar{label: "lo", smt: lo},
				watchVar{label: "hi", smt: hi},
				watchVar{label: "len", smt: bv.b.len})
		}
		return symVal{
			typ: "bytes",
			b: bytesVal{
				arr: bv.b.arr,
				off: fmt.Sprintf("(+ %s %s)", bv.b.off, lo),
				len: fmt.Sprintf("(- %s %s)", hi, lo),
			},
		}, true

	case "call":
		r1, _, ok := v.evalCallCommon(n, st)
		return r1, ok

	default:
		v.skip = "unsupported expr: " + n.Op
		return symVal{}, false
	}
	return symVal{}, false
}

func (v *vcgen) evalCall2(n *ir.Node, st *symState) (symVal, symVal, bool) {
	if n == nil || n.Op != "call" {
		v.skip = "expected call for two results"
		return symVal{}, symVal{}, false
	}
	return v.evalCallCommon(n, st)
}

func (v *vcgen) evalCallCommon(n *ir.Node, st *symState) (symVal, symVal, bool) {
	pkgPath := n.Pkg
	if pkgPath == "" {
		pkgPath = v.pkg.Path
	}
	cf := v.funcs[funcKey{pkgPath, n.Func}]
	if cf == nil {
		v.skip = "unknown callee: " + pkgPath + "." + n.Func
		return symVal{}, symVal{}, false
	}
	if len(n.Args) != len(cf.Params) {
		v.skip = "callee arity mismatch: " + n.Func
		return symVal{}, symVal{}, false
	}
	argVals := make([]symVal, len(n.Args))
	for i, a := range n.Args {
		av, ok := v.evalExpr(a, st, true)
		if !ok {
			return symVal{}, symVal{}, false
		}
		argVals[i] = av
	}
	calleeEnv := &symState{
		vars: make(map[string]symVal, len(cf.Params)+2),
		pc:   append([]string(nil), st.pc...),
	}
	for i, pa := range cf.Params {
		calleeEnv.vars[pa.Name] = argVals[i]
	}
	cfs := v.specs.Funcs[cf]
	if cfs != nil {
		for _, req := range cfs.Requires {
			cond, ok := v.evalBool(req.Node, calleeEnv, false)
			if !ok {
				return symVal{}, symVal{}, false
			}
			v.addSpecVC("requires", req, fmt.Sprintf("precondition of %s: @requires %s", cf.Name, req.Raw), st, cond)
		}
	}
	r1 := v.freshSym("call_"+cf.Name, cf.Result, &st.pc)
	var r2 symVal
	if cf.Result2 != "" {
		r2 = v.freshSym("call_"+cf.Name+"_err", cf.Result2, &st.pc)
	}
	if cfs != nil && len(cfs.Ensures) > 0 {
		calleeEnv.vars["result"] = r1
		if cf.Result2 != "" {
			calleeEnv.vars["err"] = r2
		}
		for _, ens := range cfs.Ensures {
			cond, ok := v.evalBool(ens.Node, calleeEnv, false)
			if !ok {
				return symVal{}, symVal{}, false
			}
			st.pc = append(st.pc, cond)
		}
	}
	return r1, r2, true
}

func andAll(parts []string) string {
	switch len(parts) {
	case 0:
		return "true"
	case 1:
		return parts[0]
	default:
		return "(and " + strings.Join(parts, " ") + ")"
	}
}
