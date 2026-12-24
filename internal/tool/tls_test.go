package tool

import (
	"bytes"
	"path/filepath"
	"testing"
)

func TestTLSSyscallReceipt(t *testing.T) {
	dir := mkmod(t, demo(`package demo
import ovid/io
import ovid/http

func main(io *ovid/io.Cap) i64 {
  var c *ovid/http.Client = ovid/http.NewClient(io)
  var rep *ovid/http.Reply = ovid/http.Get(io, c, "https://127.0.0.1:443/")
  return ovid/http.ReplyErr(rep)
}
`))
	bin := filepath.Join(t.TempDir(), "https_prog")
	var b bytes.Buffer
	if code := Build(dir, bin, &b); code != ExitOK {
		t.Fatalf("Build https_prog exit=%d:\n%s", code, b.String())
	}
	sum := last(t, b.String())
	var syscalls []int
	for _, v := range sum["syscalls"].([]any) {
		syscalls = append(syscalls, int(v.(float64)))
	}
	has := func(n int) bool {
		for _, s := range syscalls {
			if s == n {
				return true
			}
		}
		return false
	}
	// Requires getrandom(318), socket(41), connect(42), poll(7), clock_gettime(228).
	for _, want := range []int{7, 41, 42, 228, 318} {
		if !has(want) {
			t.Fatalf("HTTPS binary syscalls=%v missing syscall %d", syscalls, want)
		}
	}
}
