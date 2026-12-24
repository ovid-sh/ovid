package module

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	fetchTimeout  = 10 * time.Second
	fetchMaxBytes = 8 << 20
)

// FetchSpec describes one `fetch <pkg> <url> [sha256:<hex>]` line in ovid.mod.
type FetchSpec struct {
	Pkg    string
	URL    string
	SHA256 string
}

func validPkgPath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" {
			return false
		}
		for i := 0; i < len(seg); i++ {
			c := seg[i]
			alpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
			digit := c >= '0' && c <= '9'
			if (i == 0 && !alpha) || (!alpha && !digit) {
				return false
			}
		}
	}
	return true
}

func validHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < 64; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func parseFetchLine(fields []string) (FetchSpec, error) {
	if len(fields) != 3 && len(fields) != 4 {
		return FetchSpec{}, fmt.Errorf("ovid.mod: bad fetch line; want `fetch <pkg> <http-url> [sha256:<64-hex>]`")
	}
	pkg, url := fields[1], fields[2]
	if !validPkgPath(pkg) {
		return FetchSpec{}, fmt.Errorf("ovid.mod: fetch: invalid package path %q", pkg)
	}
	if !strings.HasPrefix(url, "http://") {
		return FetchSpec{}, fmt.Errorf("ovid.mod: fetch %s: url %q must start with http://", pkg, url)
	}
	var sum string
	if len(fields) == 4 {
		if !strings.HasPrefix(fields[3], "sha256:") || !validHex64(strings.TrimPrefix(fields[3], "sha256:")) {
			return FetchSpec{}, fmt.Errorf("ovid.mod: fetch %s: bad checksum %q (want sha256:<64-lowercase-hex>)", pkg, fields[3])
		}
		sum = strings.TrimPrefix(fields[3], "sha256:")
	}
	return FetchSpec{Pkg: pkg, URL: url, SHA256: sum}, nil
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func fetchPackage(root string, spec FetchSpec) ([]byte, error) {
	var cachePath string
	if spec.SHA256 != "" {
		cachePath = filepath.Join(root, ".ovid", "cache", spec.SHA256+".ov")
		if cached, err := os.ReadFile(cachePath); err == nil && sha256Hex(cached) == spec.SHA256 {
			return cached, nil
		}
	}
	client := &http.Client{
		Timeout: fetchTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Get(spec.URL)
	if err != nil {
		return nil, fmt.Errorf("fetch %s (%s): %w", spec.Pkg, spec.URL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch %s (%s): HTTP %d", spec.Pkg, spec.URL, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, fetchMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("fetch %s (%s): %w", spec.Pkg, spec.URL, err)
	}
	if len(body) > fetchMaxBytes {
		return nil, fmt.Errorf("fetch %s (%s): response exceeds %d bytes", spec.Pkg, spec.URL, fetchMaxBytes)
	}
	if spec.SHA256 != "" {
		got := sha256Hex(body)
		if got != spec.SHA256 {
			return nil, fmt.Errorf("fetch %s (%s): checksum mismatch: got %s, want %s", spec.Pkg, spec.URL, got, spec.SHA256)
		}
		writeCacheAtomic(cachePath, body)
	}
	return body, nil
}

func writeCacheAtomic(cachePath string, data []byte) {
	dir := filepath.Dir(cachePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	ok := true
	if _, err := tmp.Write(data); err != nil {
		ok = false
	}
	if err := tmp.Chmod(0o644); err != nil {
		ok = false
	}
	if err := tmp.Close(); err != nil {
		ok = false
	}
	if !ok || os.Rename(tmpPath, cachePath) != nil {
		_ = os.Remove(tmpPath)
	}
}
