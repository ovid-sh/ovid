package tool

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"ovid/internal/verify"
)

func TestCryptoNoExtraSyscalls(t *testing.T) {
	dir := mkmod(t, demo(`package demo
import ovid/io
import ovid/crypto

func main(io *ovid/io.Cap) i64 {
  var h bytes = ovid/crypto.SHA256(io, "abc")
  var mac bytes = ovid/crypto.HMACSHA256(io, h, "msg")
  var prk bytes = ovid/crypto.HKDFExtract(io, "salt", mac)
  var okm bytes, ke i64 = ovid/crypto.HKDFExpand(io, prk, "info", 32)
  if ke != 0 {
    return 1
  }
  var a *ovid/crypto.ChaCha20Poly1305, ae i64 = ovid/crypto.NewChaCha20Poly1305(io, okm)
  if ae != 0 {
    return 2
  }
  a = ovid/crypto.WithAAD(io, a, "aad")
  var nonce bytes = ovid/io.AllocBytes(io, 12)
  var sealed bytes, se i64 = ovid/crypto.Seal(io, a, nonce, "hello")
  if se != 0 {
    return 3
  }
  var pt bytes, oe i64 = ovid/crypto.Open(io, a, nonce, sealed)
  if oe != 0 || !ovid/crypto.ConstEq(pt, "hello") {
    return 4
  }
  return 0
}
`))
	bin := filepath.Join(t.TempDir(), "cryptoprog")
	var b bytes.Buffer
	if code := Build(dir, bin, &b); code != ExitOK {
		t.Fatalf("Build cryptoprog exit=%d:\n%s", code, b.String())
	}
	sum := last(t, b.String())
	var syscalls []int
	for _, v := range sum["syscalls"].([]any) {
		syscalls = append(syscalls, int(v.(float64)))
	}
	if want := []int{1, 9, 60}; !reflect.DeepEqual(syscalls, want) {
		t.Fatalf("crypto syscalls=%v, want %v", syscalls, want)
	}
}

func TestRandomBytesIncludesGetrandom(t *testing.T) {
	dir := mkmod(t, demo(`package demo
import ovid/io

func main(io *ovid/io.Cap) i64 {
  var buf bytes = ovid/io.AllocBytes(io, 32)
  if ovid/io.RandomBytes(io, buf) != 0 {
    return 1
  }
  return 0
}
`))
	bin := filepath.Join(t.TempDir(), "randprog")
	var b bytes.Buffer
	if code := Build(dir, bin, &b); code != ExitOK {
		t.Fatalf("Build randprog exit=%d:\n%s", code, b.String())
	}
	sum := last(t, b.String())
	var syscalls []int
	for _, v := range sum["syscalls"].([]any) {
		syscalls = append(syscalls, int(v.(float64)))
	}
	if want := []int{1, 9, 60, 318}; !reflect.DeepEqual(syscalls, want) {
		t.Fatalf("rand syscalls=%v, want %v", syscalls, want)
	}
}

func TestCryptoVerify(t *testing.T) {
	needZ3(t)
	dir := mkmod(t, demo(`package demo
import ovid/io
import ovid/crypto

func CheckEq(a bytes, b bytes) bool {
  return ovid/crypto.ConstEq(a, b)
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`))
	proved := map[string]bool{}
	for _, pkg := range []string{"ovid/crypto", "demo"} {
		var b bytes.Buffer
		_ = Verify(dir, VerifyOpts{Pkg: pkg, IncludeStd: true}, &b)
		for _, ln := range strings.Split(b.String(), "\n") {
			var r verify.FuncResult
			if json.Unmarshal([]byte(ln), &r) == nil && r.Fact == "verify" {
				if r.Status == "proved" {
					proved[r.Func] = true
				} else if r.Status == "failed" {
					t.Fatalf("%s failed verification: %s", r.Func, ln)
				}
			}
		}
	}
	for _, want := range []string{"fn:ovid/crypto.ConstEq", "fn:demo.CheckEq"} {
		if !proved[want] {
			t.Fatalf("expected %s to be proved; proved=%v", want, proved)
		}
	}
}
