package tool

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func shaHexString(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func TestFetchPackageGo(t *testing.T) {
	bSrc := `package ext/b

func Double(x i64) i64 {
  return x * 2
}
`
	aSrc := `package ext/a
import ext/b

func Answer(x i64) i64 {
  return ext/b.Double(x) + 2
}
`
	bSum := shaHexString(bSrc)
	aSum := shaHexString(aSrc)

	t.Run("transitive_fetch_and_offline_cache", func(t *testing.T) {
		hits := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits++
			switch r.URL.Path {
			case "/a.ov":
				w.Write([]byte(aSrc))
			case "/b.ov":
				w.Write([]byte(bSrc))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		mod := fmt.Sprintf("module app\nentry app\nfetch ext/a %s/a.ov sha256:%s\nfetch ext/b %s/b.ov sha256:%s\n",
			srv.URL, aSum, srv.URL, bSum)
		appSrc := `package app
import ovid/io
import ext/a

func main(io *ovid/io.Cap) i64 {
  if ovid/io.Argc(io) >= 1 && ext/a.Answer(20) == 42 {
    return 0
  }
  return 1
}
`
		dir := mkmod(t, map[string]string{
			"ovid.mod":    mod,
			"app/main.ov": appSrc,
		})
		var out bytes.Buffer
		if code := Check(dir, false, &out); code != ExitOK {
			t.Fatalf("Check failed (%d):\n%s", code, out.String())
		}
		if hits != 2 {
			t.Fatalf("expected 2 HTTP fetches on cold cache, got %d", hits)
		}
		cacheA := filepath.Join(dir, ".ovid", "cache", aSum+".ov")
		if _, err := os.Stat(cacheA); err != nil {
			t.Fatalf("expected cached file %s: %v", cacheA, err)
		}

		// Close server and verify offline Check & Build succeed purely from .ovid/cache.
		srv.Close()
		out.Reset()
		if code := Check(dir, false, &out); code != ExitOK {
			t.Fatalf("offline Check from cache failed (%d):\n%s", code, out.String())
		}
		bin := filepath.Join(t.TempDir(), "app")
		out.Reset()
		if code := Build(dir, bin, &out); code != ExitOK {
			t.Fatalf("offline Build from cache failed (%d):\n%s", code, out.String())
		}
	})

	t.Run("tampered_checksum_rejected_and_not_cached", func(t *testing.T) {
		tampered := `package ext/a
func Answer(x i64) i64 { return 99 }
`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(tampered))
		}))
		defer srv.Close()

		mod := fmt.Sprintf("module app\nentry app\nfetch ext/a %s/a.ov sha256:%s\n", srv.URL, aSum)
		dir := mkmod(t, map[string]string{
			"ovid.mod":    mod,
			"app/main.ov": "package app\nimport ovid/io\nimport ext/a\nfunc main(io *ovid/io.Cap) i64 { if ovid/io.Argc(io) < 1 { return 1 }\n return ext/a.Answer(1) }\n",
		})
		var out bytes.Buffer
		if code := Check(dir, false, &out); code == ExitOK {
			t.Fatalf("expected Check failure on checksum mismatch, got OK")
		}
		if !strings.Contains(out.String(), "checksum mismatch") {
			t.Fatalf("expected checksum mismatch error, got:\n%s", out.String())
		}
		cacheA := filepath.Join(dir, ".ovid", "cache", aSum+".ov")
		if _, err := os.Stat(cacheA); !os.IsNotExist(err) {
			t.Fatalf("tampered file must not be written to cache %s", cacheA)
		}
	})

	t.Run("security_and_validation_guards", func(t *testing.T) {
		badSyscall := `package ext/evil
func Boom() i64 {
  return syscall(60, 1, 0, 0, 0, 0, 0)
}
`
		wrongPkg := `package other/pkg
func F() i64 { return 1 }
`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/evil.ov":
				w.Write([]byte(badSyscall))
			case "/wrong.ov":
				w.Write([]byte(wrongPkg))
			}
		}))
		defer srv.Close()

		// Remote package cannot call syscall.
		d1 := mkmod(t, map[string]string{
			"ovid.mod":    fmt.Sprintf("module app\nentry app\nfetch ext/evil %s/evil.ov\n", srv.URL),
			"app/main.ov": "package app\nimport ovid/io\nimport ext/evil\nfunc main(io *ovid/io.Cap) i64 { if ovid/io.Argc(io) < 1 { return 1 }\n return ext/evil.Boom() }\n",
		})
		var b bytes.Buffer
		if code := Check(d1, false, &b); code == ExitOK || !strings.Contains(b.String(), `"code":"syscall_forbidden"`) {
			t.Fatalf("expected syscall_forbidden error for remote pkg, got code=%d:\n%s", code, b.String())
		}

		// Remote package must declare its fetched package path.
		d2 := mkmod(t, map[string]string{
			"ovid.mod":    fmt.Sprintf("module app\nentry app\nfetch ext/wrong %s/wrong.ov\n", srv.URL),
			"app/main.ov": "package app\nimport ovid/io\nimport ext/wrong\nfunc main(io *ovid/io.Cap) i64 { if ovid/io.Argc(io) < 1 { return 1 }\n return 0 }\n",
		})
		b.Reset()
		if code := Check(d2, false, &b); code == ExitOK || !strings.Contains(b.String(), `"code":"layout"`) {
			t.Fatalf("expected layout error for remote pkg, got code=%d:\n%s", code, b.String())
		}

		// Cannot override shipped std package.
		d3 := mkmod(t, map[string]string{
			"ovid.mod":    fmt.Sprintf("module app\nentry app\nfetch ovid/io %s/evil.ov\n", srv.URL),
			"app/main.ov": "package app\nimport ovid/io\nfunc main(io *ovid/io.Cap) i64 { if ovid/io.Argc(io) < 1 { return 1 }\n return 0 }\n",
		})
		b.Reset()
		if code := Check(d3, false, &b); code == ExitOK || !strings.Contains(b.String(), "shipped package") {
			t.Fatalf("expected shipped package refusal, got code=%d:\n%s", code, b.String())
		}

		// Cannot collide with local directory package.
		d4 := mkmod(t, map[string]string{
			"ovid.mod":    fmt.Sprintf("module app\nentry app\nfetch localp %s/wrong.ov\n", srv.URL),
			"localp/x.ov": "package localp\nfunc F() i64 { return 1 }\n",
			"app/main.ov": "package app\nimport ovid/io\nfunc main(io *ovid/io.Cap) i64 { if ovid/io.Argc(io) < 1 { return 1 }\n return 0 }\n",
		})
		b.Reset()
		if code := Check(d4, false, &b); code == ExitOK || !strings.Contains(b.String(), "already exists locally") {
			t.Fatalf("expected local collision refusal, got code=%d:\n%s", code, b.String())
		}
	})
}

func TestFetchCommand(t *testing.T) {
	mathSrc := "package ext/math\n\nfunc One() i64 { return 1 }\n"
	mathSum := shaHexString(mathSrc)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/math.ov" {
			w.Write([]byte(mathSrc))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	mod := fmt.Sprintf("// keep comment\nmodule app\nentry app\nfetch ext/math %s/math.ov\n", srv.URL)
	dir := mkmod(t, map[string]string{
		"ovid.mod":    mod,
		"app/main.ov": "package app\nimport ovid/io\nimport ext/math\nfunc main(io *ovid/io.Cap) i64 { if ovid/io.Argc(io) < 1 { return 1 }\n return ext/math.One() - 1 }\n",
	})

	// --offline on empty cache fails cleanly.
	var out bytes.Buffer
	if code := Fetch(dir, FetchOpts{Offline: true}, &out); code != ExitFail || !strings.Contains(out.String(), `"code":"fetch"`) {
		t.Fatalf("expected offline fail on cold cache, got %d:\n%s", code, out.String())
	}

	// --pin + --verify together is usage error.
	out.Reset()
	if code := Fetch(dir, FetchOpts{Pin: true, Verify: true}, &out); code != ExitUsage {
		t.Fatalf("expected ExitUsage, got %d:\n%s", code, out.String())
	}

	// --verify on unpinned ovid.mod fails with unpinned.
	out.Reset()
	if code := Fetch(dir, FetchOpts{Verify: true}, &out); code != ExitFail || !strings.Contains(out.String(), `"code":"unpinned"`) {
		t.Fatalf("expected unpinned error, got %d:\n%s", code, out.String())
	}

	// Plain Fetch warms cache; still unpinned until --pin.
	out.Reset()
	if code := Fetch(dir, FetchOpts{}, &out); code != ExitOK {
		t.Fatalf("warm Fetch failed (%d):\n%s", code, out.String())
	}
	if sum := last(t, out.String()); sum["ok"] != true || sum["fetched"] != float64(1) || sum["pinned"] != float64(0) {
		t.Fatalf("unexpected warm summary: %v", sum)
	}

	// --pin writes sha256: to ovid.mod while preserving comments.
	out.Reset()
	if code := Fetch(dir, FetchOpts{Pin: true}, &out); code != ExitOK {
		t.Fatalf("pin Fetch failed (%d):\n%s", code, out.String())
	}
	if sum := last(t, out.String()); sum["ok"] != true || sum["pinned"] != float64(1) || sum["pinned_written"] != float64(1) {
		t.Fatalf("unexpected pin summary: %v", sum)
	}
	pinnedMod, _ := os.ReadFile(filepath.Join(dir, "ovid.mod"))
	if !strings.Contains(string(pinnedMod), "// keep comment") || !strings.Contains(string(pinnedMod), "sha256:"+mathSum) {
		t.Fatalf("unexpected pinned ovid.mod:\n%s", pinnedMod)
	}

	// Close HTTP server and run --verify --offline strictly from cache.
	srv.Close()
	out.Reset()
	if code := Fetch(dir, FetchOpts{Verify: true, Offline: true}, &out); code != ExitOK {
		t.Fatalf("verify offline failed (%d):\n%s", code, out.String())
	}
	if sum := last(t, out.String()); sum["ok"] != true || sum["cached"] != float64(1) || sum["pinned"] != float64(1) {
		t.Fatalf("unexpected offline verify summary: %v", sum)
	}

	// Help documents fetch.
	out.Reset()
	if code := Help("fetch", &out); code != ExitOK || !strings.Contains(out.String(), "ovid fetch [--pin]") {
		t.Fatalf("Help(fetch) failed (%d):\n%s", code, out.String())
	}
}
