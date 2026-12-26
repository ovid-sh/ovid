package compile

import (
	"embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"ovid/internal/hostfs"
	"ovid/internal/ir"
	"ovid/internal/lower"
)

// Target returns the canonical Go platform and default output suffix.
func Target(name string) (string, string, error) {
	switch name {
	case "", "linux", "linux/amd64":
		return "linux/amd64", "", nil
	case "linux/arm64":
		return name, "", nil
	case "windows", "windows/amd64":
		return "windows/amd64", ".exe", nil
	case "windows/arm64":
		return name, ".exe", nil
	case "macos", "darwin", "macos/arm64", "darwin/arm64":
		return "darwin/arm64", "", nil
	case "macos/amd64", "darwin/amd64":
		return "darwin/amd64", "", nil
	case "wasm", "wasip1/wasm":
		return "wasip1/wasm", ".wasm", nil
	}
	return "", "", fmt.Errorf("unknown target %q (choose linux, windows, macos or wasm)", name)
}

//go:embed guest/runtime.go guest/host_*.go
var portableRuntime embed.FS

// CompilePortable uses the Go toolchain as a cross-assembler and linker.
// Only generated names and quoted data enter the temporary source file.
func CompilePortable(p *ir.Program, target string) ([]byte, error) {
	src, err := portableSource(p, target)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "ovid-build-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err = os.CopyFS(dir, portableRuntime); err != nil {
		return nil, err
	}
	if err = os.CopyFS(filepath.Join(dir, "internal", "hostfs"), hostfs.Source); err != nil {
		return nil, err
	}
	if err = os.WriteFile(filepath.Join(dir, "guest", "program.go"), []byte(src), 0600); err != nil {
		return nil, err
	}
	const main = `package main
import "ovid/guest"
func main() { guest.Main() }
`
	if err = os.WriteFile(filepath.Join(dir, "main.go"), []byte(main), 0600); err != nil {
		return nil, err
	}
	// The temporary build runs outside Ovid's module. Give it the same
	// minimum Go version so an older go on PATH cannot silently build it.
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module ovid\n\ngo 1.27.5\n"), 0600); err != nil {
		return nil, err
	}
	goos, arch, _ := strings.Cut(target, "/")
	cmd := exec.Command("go", "-C", dir, "build", "-trimpath", "-ldflags=-s -w", "-o", "program", "main.go")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+arch, "GOWORK=off", "GO111MODULE=on", "GOFLAGS=")
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("go build for %s: %w: %s", target, err, out)
	}
	return os.ReadFile(filepath.Join(dir, "program"))
}

type portable struct {
	*cg
	strings.Builder
	err     error
	windows bool
}

func portableSource(p *ir.Program, target string) (string, error) {
	p = lower.Clone(p)
	// Lowering splits bytes into two words but Func has only two result slots.
	results := map[string]int{}
	for _, pkg := range p.Packages {
		for _, fn := range pkg.Funcs {
			n := 1
			if fn.Result == "bytes" {
				n++
			}
			if fn.Result2 != "" {
				n++
			}
			results[pkg.Path+"."+fn.Name] = n
		}
	}
	if err := lower.Program(p); err != nil {
		return "", err
	}
	c, err := newGenerator(p, CompileOpts{})
	if err != nil {
		return "", err
	}
	g := &portable{cg: c, windows: strings.HasPrefix(target, "windows/")}
	g.line("package guest")
	entry := p.Entry + ".main"
	live := reachable(p, entry)
	for i := range p.Packages {
		pkg := &p.Packages[i]
		for j := range pkg.Funcs {
			fn := &pkg.Funcs[j]
			key := pkg.Path + "." + fn.Name
			if !live[key] {
				continue
			}
			c.prepareFunc(pkg, fn)
			g.line("func f%d(", c.funcLabel[key])
			for k := range fn.Params {
				g.line("v%d int64,", k)
			}
			g.line(") (%s) {", strings.Repeat("int64,", results[key]))
			for k := len(fn.Params); k < len(c.locals); k++ {
				g.line("var v%d int64; _ = v%d", k, k)
			}
			// The native DirLen scans for '/'. Windows paths also use '\'.
			if g.windows && key == "ovid/io.DirLen" {
				g.line("return windowsDirLen(v0,v1)")
			} else {
				g.stmts(fn.Body)
			}
			g.line("panic(\"missing return\")\n}")
			if g.err != nil {
				return "", fmt.Errorf("%s: %w", key, g.err)
			}
		}
	}
	g.line("func Main(){ start(%q, f%d) }", string(c.ro), c.funcLabel[entry])
	return g.String(), nil
}

func (g *portable) line(format string, args ...any) { fmt.Fprintf(&g.Builder, format+"\n", args...) }
func localName(ref map[*ir.Node]int, n *ir.Node) string {
	if i, ok := ref[n]; ok {
		return "v" + strconv.Itoa(i)
	}
	return "_"
}
func (g *portable) offset(n *ir.Node) int32 {
	off, err := g.fieldOff(n.Base, n.Name)
	if err != nil {
		g.err = err
	}
	return off
}

func (g *portable) stmts(body []*ir.Node) {
	for _, s := range body {
		switch s.Op {
		case "var", "assign":
			g.line("%s = %s", localName(g.ref, s), g.expr(s.Val))
		case "var2", "assign2":
			lhs := localName(g.ref, s) + "," + localName(g.ref2, s)
			if len(s.Args) > 0 {
				lhs += "," + localName(g.ref3, s)
			}
			g.line("%s = %s", lhs, g.expr(s.Val))
		case "setfield":
			g.line("store64(%s+%d,%s)", g.expr(s.Base), g.offset(s), g.expr(s.Val))
		case "store8", "store16", "store32", "store64":
			g.line("%s(%s,%s)", s.Op, g.expr(s.Addr), g.expr(s.Val))
		case "chk":
			g.line("check(%s,%s)", g.expr(s.Addr), g.expr(s.Val))
		case "expr":
			// A call statement can discard any number of results. All
			// other expressions need a blank assignment in Go.
			if s.Val.Op == "call" {
				g.line("%s", g.expr(s.Val))
			} else {
				g.line("_ = %s", g.expr(s.Val))
			}
		case "return":
			// Evaluate result words from right to left like the native backend.
			g.line("{")
			if len(s.Args) > 0 {
				g.line("third := %s", g.expr(s.Args[0]))
			}
			tail := ""
			if s.Val2 != nil {
				g.line("second := %s", g.expr(s.Val2))
				tail = ",second"
			}
			if len(s.Args) > 0 {
				tail += ",third"
			}
			g.line("return %s%s\n}", g.expr(s.Val), tail)
		case "if":
			g.line("if %s != 0 {", g.expr(s.Cond))
			g.stmts(s.Then)
			g.line("} else {")
			g.stmts(s.Else)
			g.line("}")
		case "while":
			g.line("for %s != 0 {", g.expr(s.Cond))
			g.stmts(s.Body)
			g.line("}")
		case "break", "continue":
			g.line("%s", s.Op)
		default:
			g.err = fmt.Errorf("unsupported statement %s", s.Op)
		}
	}
}

var infix = map[string]string{"wadd": "+", "wsub": "-", "wmul": "*", "and": "&", "or": "|", "xor": "^", "eq": "==", "ne": "!=", "lt": "<", "le": "<=", "gt": ">", "ge": ">="}

func (g *portable) expr(n *ir.Node) string {
	if n == nil {
		return "word(0)"
	}
	// A function call keeps even literal arithmetic at runtime (including
	// wrapping operations and unreachable divisions by zero).
	literal := func(v int64) string { return fmt.Sprintf("word(%d)", v) }
	switch n.Op {
	case "int":
		return literal(n.Int)
	case "bool":
		if n.Bool {
			return literal(1)
		}
		return literal(0)
	case "name":
		if n.Pkg != "" {
			v, err := g.pkgConst(n)
			if err != nil {
				g.err = err
			}
			return literal(v)
		}
		if i, ok := g.ref[n]; ok {
			return fmt.Sprintf("v%d", i)
		}
		if v, ok := g.consts[n.Name]; ok {
			return literal(v)
		}
	case "sizeof":
		v, err := g.sizeOf(n.Type)
		if err != nil {
			g.err = err
		}
		return literal(v)
	case "strptr":
		return fmt.Sprintf("word(roBase+%d)", g.intern(n.Str))
	case "strlen":
		return literal(int64(len(n.Str)))
	case "index", "len":
		off, count, err := g.table(n)
		if err != nil {
			g.err = err
		}
		if n.Op == "len" {
			return literal(int64(count))
		}
		return fmt.Sprintf("load64(roBase+%d+8*check(%s,%d))", off, g.expr(n.Arg), count)
	case "bload":
		return fmt.Sprintf("load8(%s+check(%s,%s))", g.expr(n.Base), g.expr(n.Left), g.expr(n.Right))
	case "field":
		return fmt.Sprintf("load64(%s+%d)", g.expr(n.Base), g.offset(n))
	case "cast":
		return g.expr(n.Arg)
	case "not":
		return "boolean(" + g.expr(n.Arg) + "==0)"
	case "bnot":
		return "(^" + g.expr(n.Arg) + ")"
	case "neg":
		return "sub(0," + g.expr(n.Arg) + ")"
	case "load8", "load16", "load32", "load64", "bswap16", "bswap32", "bswap64":
		return n.Op + "(" + g.expr(n.Arg) + ")"
	case "call", "syscall":
		name := "syscall"
		if n.Op == "call" {
			path := n.Pkg
			if path == "" {
				path = g.pkg.Path
			}
			// On Windows, WriteFileDurable already flushed the file and
			// published it with MOVEFILE_WRITE_THROUGH. There is no
			// directory fsync. Keep explicit user calls to SyncPath intact.
			if g.windows && g.pkg.Path == "ovid/io" && g.fn.Name == "WriteFileDurable" && n.Func == "SyncPath" {
				return "word(0)"
			}
			name = fmt.Sprintf("f%d", g.funcLabel[path+"."+n.Func])
		}
		var args []string
		for _, arg := range n.Args {
			args = append(args, g.expr(arg))
		}
		return name + "(" + strings.Join(args, ",") + ")"
	case "land", "lor":
		// A scalar cast can produce a bool other than 0 or 1. Only the
		// short-circuit branch produces a canonical boolean in the ELF backend.
		test, result := "==", 0
		if n.Op == "lor" {
			test, result = "!=", 1
		}
		return fmt.Sprintf("func() int64 { if %s %s 0 { return %d }; return %s }()", g.expr(n.Left), test, result, g.expr(n.Right))
	case "eq", "ne", "lt", "le", "gt", "ge":
		return fmt.Sprintf("boolean(%s %s %s)", g.expr(n.Left), infix[n.Op], g.expr(n.Right))
	case "and", "or", "xor", "wadd", "wsub", "wmul":
		return fmt.Sprintf("(%s %s %s)", g.expr(n.Left), infix[n.Op], g.expr(n.Right))
	case "add", "sub", "mul", "div", "mod", "shl", "shr", "ushr", "umulhi", "udiv", "urem", "ult":
		return fmt.Sprintf("%s(%s,%s)", n.Op, g.expr(n.Left), g.expr(n.Right))
	}
	g.err = fmt.Errorf("unsupported expression %s %s", n.Op, n.Name)
	return ""
}
