package verify

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"os"
	"path/filepath"
	"strconv"
)

const verifyCacheVersion = "v2"

type cachedResult struct {
	Status      string         `json:"status"`
	Checks      int            `json:"checks"`
	Failures    []CheckFailure `json:"failures,omitempty"`
	ProvedStmts []string       `json:"proved_stmts,omitempty"`
}

func resolveCacheDir(opts Options) (string, bool) {
	if opts.NoCache || os.Getenv("OVID_NO_CACHE") != "" {
		return "", false
	}
	if opts.CacheDir != "" {
		return opts.CacheDir, true
	}
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		return "", false
	}
	return filepath.Join(base, "ovid", "verify-"+verifyCacheVersion), true
}

func z3Identity(z3Path string) (string, bool) {
	st, err := os.Stat(z3Path)
	if err != nil {
		return "", false
	}
	return fmt.Sprintf("%s|%d|%d", z3Path, st.Size(), st.ModTime().UnixNano()), true
}

func hashStr(h hash.Hash, s string) {
	var lenBuf [8]byte
	binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(s)))
	_, _ = h.Write(lenBuf[:])
	_, _ = h.Write([]byte(s))
}

func planCacheKey(z3ID string, timeoutMS int, plan *funcPlan) string {
	h := sha256.New()
	hashStr(h, verifyCacheVersion)
	hashStr(h, z3ID)
	hashStr(h, strconv.Itoa(timeoutMS))
	hashStr(h, plan.prelude)
	hashStr(h, strconv.Itoa(len(plan.vcs)))
	for _, item := range plan.vcs {
		hashStr(h, item.kind)
		hashStr(h, item.stmtID)
		hashStr(h, item.file)
		hashStr(h, strconv.Itoa(item.line))
		hashStr(h, item.source)
		hashStr(h, item.detail)
		hashStr(h, strconv.Itoa(len(item.pc)))
		for _, p := range item.pc {
			hashStr(h, p)
		}
		hashStr(h, item.cond)
		hashStr(h, strconv.Itoa(len(item.watch)))
		for _, w := range item.watch {
			hashStr(h, w.label)
			hashStr(h, w.smt)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func loadCacheEntry(dir, key string) (*cachedResult, bool) {
	b, err := os.ReadFile(filepath.Join(dir, key+".json"))
	if err != nil {
		return nil, false
	}
	var cr cachedResult
	if err := json.Unmarshal(b, &cr); err != nil {
		return nil, false
	}
	switch cr.Status {
	case "proved", "refuted", "unknown":
		return &cr, true
	default:
		return nil, false
	}
}

func saveCacheEntry(dir, key string, r cachedResult) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, filepath.Join(dir, key+".json")); err != nil {
		_ = os.Remove(tmpName)
	}
}
