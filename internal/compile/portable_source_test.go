package compile

import (
	"go/parser"
	"go/token"
	"ovid/internal/ir"
	"strings"
	"testing"
)

func TestPortableExpression(t *testing.T) {
	sum := &ir.Node{ID: "e1", Op: "add", Left: nInt("e2", 40), Right: nInt("e3", 2)}
	input := prog(mainFn(ret("s1", sum)))
	src, err := portableSource(input, "darwin/arm64")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = parser.ParseFile(token.NewFileSet(), "program.go", src, 0); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ReplaceAll(src, " ", ""), "add(word(40),word(2))") {
		t.Fatal(src)
	}
	if _, err := Compile(input); err != nil {
		t.Fatal(err)
	}
}
