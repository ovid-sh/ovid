package verify

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestVerifyParallelAndCache(t *testing.T) {
	needZ3(t)

	srcA := `package demo
import ovid/io

// @ensures result >= 0
func Abs(x i64) i64 {
  if x == -9223372036854775808 {
    return 0
  }
  if x < 0 {
    return -x
  }
  return x
}

// @requires 0 <= i && i < len(b)
func ByteAt(b bytes, i i64) i64 {
  return b[i]
}

func SafePair(a i64, b i64) i64 {
  return Abs(a) + ByteAt("abcd", 2)
}

func UncheckedInc(x i64) i64 {
  return x + 1
}

func SkipMe(io *ovid/io.Cap) i64 {
  var p i64 = ovid/io.Alloc(io, 8)
  return load64(p)
}

func main(io *ovid/io.Cap) i64 {
  return SafePair(5, 6) - SafePair(5, 6)
}
`
	m := loadTestModule(t, map[string]string{"demo/main.ov": srcA})

	// 1. Serial, uncached.
	resSerial, err := VerifyModule(m, Options{Jobs: 1, NoCache: true}, false)
	if err != nil {
		t.Fatalf("serial VerifyModule: %v", err)
	}

	// 2. Parallel (Jobs: 4), uncached.
	resParallel, err := VerifyModule(m, Options{Jobs: 4, NoCache: true}, false)
	if err != nil {
		t.Fatalf("parallel VerifyModule: %v", err)
	}

	stripMS := func(rs []FuncResult) []FuncResult {
		out := make([]FuncResult, len(rs))
		for i, r := range rs {
			r.MS = 0
			out[i] = r
		}
		return out
	}
	if !reflect.DeepEqual(stripMS(resSerial), stripMS(resParallel)) {
		t.Fatalf("serial vs parallel mismatch:\nserial:   %+v\nparallel: %+v", resSerial, resParallel)
	}

	// 3. Cold run with dedicated CacheDir populates cache files.
	cacheDir := filepath.Join(t.TempDir(), "verify-cache")
	resCold, err := VerifyModule(m, Options{Jobs: 4, CacheDir: cacheDir}, false)
	if err != nil {
		t.Fatalf("cold cached VerifyModule: %v", err)
	}
	if !reflect.DeepEqual(stripMS(resSerial), stripMS(resCold)) {
		t.Fatalf("serial vs cold-cached mismatch:\nserial: %+v\ncold:   %+v", resSerial, resCold)
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatalf("ReadDir cacheDir: %v", err)
	}
	if len(entries) == 0 {
		t.Fatalf("expected cache entries in %s", cacheDir)
	}

	// 4. Warm run hits cache and produces identical results.
	resWarm, err := VerifyModule(m, Options{Jobs: 4, CacheDir: cacheDir}, false)
	if err != nil {
		t.Fatalf("warm cached VerifyModule: %v", err)
	}
	if !reflect.DeepEqual(stripMS(resSerial), stripMS(resWarm)) {
		t.Fatalf("serial vs warm-cached mismatch:\nserial: %+v\nwarm:   %+v", resSerial, resWarm)
	}

	// 5. Editing a callee @ensures spec must invalidate caller cache key.
	srcB := strings.Replace(srcA, "// @ensures result >= 0\nfunc Abs(x i64) i64 {", "// @ensures result >= 10\nfunc Abs(x i64) i64 {", 1)
	m2 := loadTestModule(t, map[string]string{"demo/main.ov": srcB})
	resModified, err := VerifyModule(m2, Options{Jobs: 4, CacheDir: cacheDir}, false)
	if err != nil {
		t.Fatalf("modified VerifyModule: %v", err)
	}
	var absRes FuncResult
	for _, r := range resModified {
		if r.Func == "fn:demo.Abs" {
			absRes = r
		}
	}
	if absRes.Status != "refuted" {
		t.Fatalf("expected modified Abs to be refuted (cache invalidated), got %+v", absRes)
	}
}
