package tool

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"ovid/internal/compile"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The corpus is tests/ at the repository root: plain Ovid programs whose
// expectations are comments in the source (see tests/README.md). A case is
// a single .ov file, which becomes demo/main.ov of a module named demo, or
// a directory with its own ovid.mod.

// corpusCase is one program of the corpus, ready to load.
type corpusCase struct {
	name  string            // path under tests/, without .ov
	root  string            // module root to check and build
	files map[string]string // source by module-relative path
	shown map[string]string // the same keys, as paths under tests/ for messages
}

// corpus lists the cases of tests/<kind>.
func corpus(t *testing.T, kind string) []corpusCase {
	t.Helper()
	base := filepath.Join(repo(t), "tests", kind)
	ents, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	var cases []corpusCase
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p := filepath.Join(base, e.Name())
		c := corpusCase{files: map[string]string{}, shown: map[string]string{}}
		switch {
		case e.IsDir():
			c.name, c.root = kind+"/"+e.Name(), p
			err := filepath.WalkDir(p, func(f string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() || !strings.HasSuffix(f, ".ov") {
					return err
				}
				src, err := os.ReadFile(f)
				rel, _ := filepath.Rel(p, f)
				rel = filepath.ToSlash(rel)
				c.files[rel], c.shown[rel] = string(src), "tests/"+c.name+"/"+rel
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
		case strings.HasSuffix(e.Name(), ".ov"):
			src, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			c.name = kind + "/" + strings.TrimSuffix(e.Name(), ".ov")
			c.root = mkmod(t, map[string]string{"demo/main.ov": string(src)})
			c.files["demo/main.ov"], c.shown["demo/main.ov"] = string(src), "tests/"+kind+"/"+e.Name()
		default:
			continue
		}
		cases = append(cases, c)
	}
	if len(cases) == 0 {
		t.Fatalf("no cases in %s", base)
	}
	return cases
}

// sortedFiles returns the case's module-relative paths in order.
func (c *corpusCase) sortedFiles() []string {
	var rels []string
	for rel := range c.files {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	return rels
}

// runWant is what a tests/run case expects of its program.
type runWant struct {
	exit   int
	stdout string
	stdin  string
	args   []string
}

// directive returns the text after "// key:" when line is that comment.
func directive(line, key string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(line), "// "+key+":")
	return strings.TrimSpace(rest), ok
}

func (c *corpusCase) runWant() (runWant, error) {
	var w runWant
	exitAt := ""
	for _, rel := range c.sortedFiles() {
		for i, line := range strings.Split(c.files[rel], "\n") {
			at := fmt.Sprintf("%s:%d", c.shown[rel], i+1)
			if v, ok := directive(line, "exit"); ok {
				n, err := strconv.Atoi(v)
				if err != nil {
					return w, fmt.Errorf("%s: exit wants a number, got %q", at, v)
				}
				if exitAt != "" {
					return w, fmt.Errorf("%s: a second exit, after %s", at, exitAt)
				}
				w.exit, exitAt = n, at
			} else if v, ok := directive(line, "stdout"); ok {
				s, err := strconv.Unquote(v)
				if err != nil {
					return w, fmt.Errorf("%s: stdout wants a quoted string, got %s", at, v)
				}
				w.stdout += s
			} else if v, ok := directive(line, "stdin"); ok {
				s, err := strconv.Unquote(v)
				if err != nil {
					return w, fmt.Errorf("%s: stdin wants a quoted string, got %s", at, v)
				}
				w.stdin += s
			} else if v, ok := directive(line, "args"); ok {
				w.args = append(w.args, strings.Fields(v)...)
			}
		}
	}
	return w, nil
}

// TestCorpusRun builds every program of tests/run and, where the host can
// execute the result, checks its exit code and stdout.
func TestCorpusRun(t *testing.T) {
	testCorpusRun(t, "")
}

// Run with OVID_TEST_WASI=1 and Node 26+ to exercise portable codegen.
func TestCorpusWASI(t *testing.T) {
	if os.Getenv("OVID_TEST_WASI") != "1" {
		t.Skip("set OVID_TEST_WASI=1 to run the WASI corpus")
	}
	testCorpusRun(t, "wasm")
}

func testCorpusRun(t *testing.T, target string) {
	var builder compile.PortableBuilder
	defer builder.Close()
	for _, c := range corpus(t, "run") {
		t.Run(c.name, func(t *testing.T) {
			want, err := c.runWant()
			if err != nil {
				t.Fatal(err)
			}
			bin := filepath.Join(t.TempDir(), "prog")
			var b bytes.Buffer
			if code := buildWith(c.root, BuildOpts{Target: target, Out: bin}, &b, &builder); code != 0 {
				t.Fatalf("tests/%s does not build:\n%s", c.name, b.String())
			}
			if target == "" && !canExec {
				t.Skipf("built only: %s/%s cannot execute linux/amd64 binaries", runtime.GOOS, runtime.GOARCH)
			}
			var stdout, stderr bytes.Buffer
			cmd := exec.Command(bin, want.args...)
			if target == "wasm" {
				// Give close_handle a writable /dev/null stand-in inside the guest.
				root := t.TempDir()
				if err := os.Mkdir(filepath.Join(root, "dev"), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "dev", "null"), nil, 0600); err != nil {
					t.Fatal(err)
				}
				cmd = exec.Command("node", append([]string{"testdata/wasi.cjs", root, bin}, want.args...)...)
			}
			cmd.Stdin = strings.NewReader(want.stdin)
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			exit := 0
			if err := cmd.Run(); err != nil {
				ee, ok := err.(*exec.ExitError)
				if !ok {
					t.Fatal(err)
				}
				exit = ee.ExitCode()
			}
			var diff []string
			if exit != want.exit {
				diff = append(diff, fmt.Sprintf("exit: want %d, got %d", want.exit, exit))
			}
			if stdout.String() != want.stdout {
				diff = append(diff, fmt.Sprintf("stdout: want %q, got %q", want.stdout, stdout.String()))
			}
			if len(diff) > 0 {
				if stderr.Len() > 0 {
					diff = append(diff, fmt.Sprintf("stderr: %q", stderr.String()))
				}
				t.Fatalf("tests/%s:\n  %s", c.name, strings.Join(diff, "\n  "))
			}
		})
	}
}

// wantErr is one `// error: code [col] [expected="..."] [got="..."]
// [hint="..."] [message="..."]` comment: a diagnostic with that code is
// expected on the comment's own line, with those fields when they are
// given.
type wantErr struct {
	file  string // module-relative
	line  int
	col   int // 0: any
	code  string
	attrs map[string]string // expected, got, hint, message
	text  string            // the comment after "// error: ", for messages
}

var (
	// errDirective matches all of what follows one "// error:".
	errDirective = regexp.MustCompile(`^ ([a-z_]+)(?: (\d+))?((?: (?:expected|got|hint|message)="(?:[^"\\]|\\.)*")*)\s*$`)
	errAttr      = regexp.MustCompile(` (expected|got|hint|message)=("(?:[^"\\]|\\.)*")`)
)

func (c *corpusCase) wantErrs() ([]wantErr, error) {
	var ws []wantErr
	for _, rel := range c.sortedFiles() {
		for i, line := range strings.Split(c.files[rel], "\n") {
			// Each "// error:" runs to the next one or the end of the line,
			// and all of it must parse: a typo must not weaken the check.
			for _, seg := range strings.Split(line, "// error:")[1:] {
				m := errDirective.FindStringSubmatch(seg)
				if m == nil {
					return nil, fmt.Errorf("%s:%d: malformed comment `// error:%s`; want: code [col] [expected=\"...\"] [got=\"...\"] [hint=\"...\"] [message=\"...\"]",
						c.shown[rel], i+1, strings.TrimRight(seg, " "))
				}
				col, _ := strconv.Atoi(m[2])
				w := wantErr{file: rel, line: i + 1, col: col, code: m[1], attrs: map[string]string{},
					text: strings.TrimSpace(seg)}
				for _, a := range errAttr.FindAllStringSubmatch(m[3], -1) {
					v, err := strconv.Unquote(a[2])
					if err != nil {
						return nil, fmt.Errorf("%s:%d: %s wants a quoted string, got %s", c.shown[rel], i+1, a[1], a[2])
					}
					w.attrs[a[1]] = v
				}
				ws = append(ws, w)
			}
		}
	}
	return ws, nil
}

// diag is one reported error, its file made module-relative.
type diag struct {
	Fact, Code, Message, File string
	Line, Col                 int
	Expected, Got, Hint       string
}

// attrs is d's optional fields, written as a comment gives them.
func attrs(d diag) string {
	s := ""
	for _, kv := range [][2]string{{"expected", d.Expected}, {"got", d.Got}, {"hint", d.Hint}} {
		if kv[1] != "" {
			s += fmt.Sprintf(" %s=%q", kv[0], kv[1])
		}
	}
	return s
}

// diags reads the errors out of a check's JSON lines.
func (c *corpusCase) diags(t *testing.T, out string) []diag {
	t.Helper()
	var got []diag
	for _, ln := range strings.Split(strings.TrimSpace(out), "\n") {
		var d diag
		if err := json.Unmarshal([]byte(ln), &d); err != nil {
			t.Fatalf("not JSON: %q", ln)
		}
		if d.Fact == "truncated" {
			t.Fatalf("tests/%s: more than %d errors", c.name, maxErrors)
		}
		if d.Fact == "error" {
			// Diagnostics name files relative to the working
			// directory; make them module-relative like wants.
			if abs, err := filepath.Abs(d.File); err == nil {
				if rel, err := filepath.Rel(c.root, abs); err == nil && c.files[filepath.ToSlash(rel)] != "" {
					d.File = filepath.ToSlash(rel)
				}
			}
			got = append(got, d)
		}
	}
	return got
}

// TestCorpusFail checks every program of tests/fail: the diagnostics must be
// exactly the ones its "// error:" comments name.
func TestCorpusFail(t *testing.T) {
	for _, c := range corpus(t, "fail") {
		t.Run(c.name, func(t *testing.T) {
			wants, err := c.wantErrs()
			if err != nil {
				t.Fatal(err)
			}
			if len(wants) == 0 {
				t.Fatalf("tests/%s has no // error: comment", c.name)
			}
			var b bytes.Buffer
			Check(c.root, false, &b)
			got := c.diags(t, b.String())
			var diff []string
			met := make([]bool, len(wants))
			for _, d := range got {
				// With -v: what was reported, in the form a comment takes.
				t.Logf("%s:%d: // error: %s %d%s", cmp.Or(c.shown[d.File], d.File), d.Line, d.Code, d.Col, attrs(d))
				found := false
				for i, w := range wants {
					// A diagnostic without a position matches by code alone.
					here := d.Line == 0 || (d.Line == w.line && d.File == w.file)
					same := true
					for k, v := range w.attrs {
						same = same && v == map[string]string{"expected": d.Expected, "got": d.Got, "hint": d.Hint, "message": d.Message}[k]
					}
					if !met[i] && d.Code == w.code && here && same && (w.col == 0 || d.Line == 0 || d.Col == w.col) {
						met[i], found = true, true
						break
					}
				}
				if !found {
					diff = append(diff, fmt.Sprintf("unexpected: %s:%d: %s %d%s (%s)", cmp.Or(c.shown[d.File], d.File), d.Line, d.Code, d.Col, attrs(d), d.Message))
				}
			}
			for i, w := range wants {
				if !met[i] {
					diff = append(diff, fmt.Sprintf("missing:    %s:%d: %s", c.shown[w.file], w.line, w.text))
				}
			}
			if len(diff) > 0 {
				t.Fatalf("tests/%s:\n  %s", c.name, strings.Join(diff, "\n  "))
			}
		})
	}
}

// TestCorpusDirectives: a run case with a second exit is refused, while
// stdout, stdin, and args add up across lines.
func TestCorpusDirectives(t *testing.T) {
	c := corpusCase{
		files: map[string]string{"demo/main.ov": "// exit: 1\n// stdout: \"a\"\n// stdout: \"b\\n\"\n// args: x\n// args: y z\n// stdin: \"p\\r\\n\"\n// stdin: \"q\"\n"},
		shown: map[string]string{"demo/main.ov": "run/d.ov"},
	}
	w, err := c.runWant()
	if err != nil || w.exit != 1 || w.stdout != "ab\n" || strings.Join(w.args, ",") != "x,y,z" || w.stdin != "p\r\nq" {
		t.Fatalf("want exit 1, stdout \"ab\\n\", args x,y,z, stdin \"p\\r\\nq\"; got %+v, %v", w, err)
	}
	c.files["demo/main.ov"] += "// exit: 2\n"
	if _, err := c.runWant(); err == nil || err.Error() != "run/d.ov:8: a second exit, after run/d.ov:1" {
		t.Fatalf("second exit: %v", err)
	}
}
