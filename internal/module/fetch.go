package module

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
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
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return FetchSpec{}, fmt.Errorf("ovid.mod: fetch %s: url %q must start with http:// or https://", pkg, url)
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

// ParseFetches reads <root>/ovid.mod and returns all declared fetch entries in order.
func ParseFetches(root string) ([]FetchSpec, []byte, error) {
	modSrc, err := os.ReadFile(filepath.Join(root, "ovid.mod"))
	if err != nil {
		return nil, nil, err
	}
	var specs []FetchSpec
	seen := map[string]bool{}
	for _, ln := range strings.Split(string(modSrc), "\n") {
		f := strings.Fields(ln)
		if len(f) == 0 || strings.HasPrefix(f[0], "//") || f[0] != "fetch" {
			continue
		}
		spec, perr := parseFetchLine(f)
		if perr != nil {
			return nil, nil, perr
		}
		if seen[spec.Pkg] {
			return nil, nil, fmt.Errorf("ovid.mod: duplicate fetch for %s", spec.Pkg)
		}
		if shipped(spec.Pkg) {
			return nil, nil, fmt.Errorf("ovid.mod: cannot fetch shipped package %s", spec.Pkg)
		}
		seen[spec.Pkg] = true
		specs = append(specs, spec)
	}
	return specs, modSrc, nil
}

// An explicit CurvePreferences list bypasses Go's default ML-KEM
// switches. Match GODEBUG's last-setting-wins behavior for both.
type fetchPolicy int

const (
	allHybrids fetchPolicy = iota
	x25519Hybrid
	classicalFirst
	classicalRetry
)

func currentFetchPolicy() fetchPolicy {
	mlkem, secp := true, true
	for setting := range strings.SplitSeq(os.Getenv("GODEBUG"), ",") {
		key, value, ok := strings.Cut(setting, "=")
		if !ok {
			continue
		}
		switch key {
		case "tlsmlkem":
			mlkem = value != "0"
		case "tlssecpmlkem":
			secp = value != "0"
		}
	}
	if !mlkem {
		return classicalFirst
	}
	if !secp {
		return x25519Hybrid
	}
	return allHybrids
}

// System roots share connections only within the same TLS policy.
var systemFetchPools = [...]func() *http.Transport{
	allHybrids:     sync.OnceValue(func() *http.Transport { return newFetchTransport(nil, allHybrids) }),
	x25519Hybrid:   sync.OnceValue(func() *http.Transport { return newFetchTransport(nil, x25519Hybrid) }),
	classicalFirst: sync.OnceValue(func() *http.Transport { return newFetchTransport(nil, classicalFirst) }),
	classicalRetry: sync.OnceValue(func() *http.Transport { return newFetchTransport(nil, classicalRetry) }),
}

func fetchTransport(roots *x509.CertPool, policy fetchPolicy) *http.Transport {
	if roots == nil {
		return systemFetchPools[policy]()
	}
	return newFetchTransport(roots, policy)
}

func fetchTLSConfig(roots *x509.CertPool, policy fetchPolicy) *tls.Config {
	// Ovid servers require an initial X25519 share. Go 1.27 prefers
	// P-384 and P-521 over X25519 regardless of list order, so omit
	// those groups on the first attempt without a hybrid share.
	curves := []tls.CurveID{tls.X25519, tls.CurveP256}
	if policy != classicalFirst {
		curves = append(curves, tls.CurveP384, tls.CurveP521)
	}
	if policy == allHybrids || policy == x25519Hybrid {
		curves = append(curves, tls.X25519MLKEM768)
	}
	if policy == allHybrids {
		curves = append(curves, tls.SecP256r1MLKEM768, tls.SecP384r1MLKEM1024)
	}
	return &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12, CurvePreferences: curves}
}

func newFetchTransport(roots *x509.CertPool, policy fetchPolicy) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	if roots != nil {
		// OVID_CA_FILE historically bypasses environment proxies.
		t.Proxy = nil
	}
	t.TLSClientConfig = fetchTLSConfig(roots, policy)
	return t
}

// net/http uses DialTLSContext for the HTTPS proxy and TLSClientConfig
// for the origin after CONNECT. Keep the two negotiations independent.
func proxyPool(origin fetchPolicy) func() *http.Transport {
	return sync.OnceValue(func() *http.Transport {
		t := newFetchTransport(nil, origin)
		t.DialTLSContext = dialFetchProxy
		return t
	})
}

var (
	proxyFirst = proxyPool(classicalFirst)
	proxyRetry = proxyPool(classicalRetry)
)

func retryHandshake(ctx context.Context, err error) bool {
	_, invalid := errors.AsType[*tls.CertificateVerificationError](err)
	return err != nil && ctx.Err() == nil && !invalid
}

func dialFetchProxy(ctx context.Context, network, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	// net/http may detach a pooled dial from its request's deadline.
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	var dialer net.Dialer
	for policy := classicalFirst; ; policy = classicalRetry {
		raw, err := dialer.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		cfg := fetchTLSConfig(nil, policy)
		cfg.ServerName = host
		conn := tls.Client(raw, cfg)
		err = conn.HandshakeContext(ctx)
		if err == nil {
			return conn, nil
		}
		raw.Close()
		if policy == classicalRetry || !retryHandshake(ctx, err) {
			return nil, err
		}
	}
}

// Fetch with the Ovid-compatible share first. A failed handshake can
// be retried with all classical groups if no HTTP request was sent.
func fetchResponse(client *http.Client, req *http.Request, roots *x509.CertPool, policy fetchPolicy) (*http.Response, error) {
	if policy != classicalFirst {
		return client.Do(req)
	}
	// A plain HTTP target can also have a TLS proxy hop. Custom CAs
	// always connect directly, regardless of environment settings.
	viaHTTPSProxy := false
	if roots == nil {
		proxy, err := http.ProxyFromEnvironment(req)
		if err != nil {
			return nil, err
		}
		if proxy != nil && proxy.Scheme == "https" {
			viaHTTPSProxy = true
			client.Transport = proxyFirst()
		}
	}
	var failedTLS, connected atomic.Bool
	trace := &httptrace.ClientTrace{
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) { failedTLS.Store(err != nil) },
		GotConn:          func(httptrace.GotConnInfo) { connected.Store(true) },
	}
	resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
	if !failedTLS.Load() || connected.Load() || !retryHandshake(req.Context(), err) {
		return resp, err
	}
	// The client belongs to this fetch. Keep the deadline and trust roots.
	if viaHTTPSProxy {
		client.Transport = proxyRetry()
	} else {
		client.Transport = fetchTransport(roots, classicalRetry)
	}
	return client.Do(req)
}

// ResolveFetch loads spec from .ovid/cache (when pinned) or fetches it over HTTP,
// verifying checksums and populating .ovid/cache/<sha256>.ov when not offline.
func ResolveFetch(root string, spec FetchSpec, offline bool) (data []byte, sha string, fromCache bool, err error) {
	return ResolveFetchContext(context.Background(), root, spec, offline)
}

// ResolveFetchContext cancels an in-flight download when the writer stops.
func ResolveFetchContext(ctx context.Context, root string, spec FetchSpec, offline bool) (data []byte, sha string, fromCache bool, err error) {
	if spec.SHA256 != "" {
		cachePath := filepath.Join(root, ".ovid", "cache", spec.SHA256+".ov")
		if cached, rerr := os.ReadFile(cachePath); rerr == nil && sha256Hex(cached) == spec.SHA256 {
			return cached, spec.SHA256, true, nil
		}
	}
	if offline {
		return nil, "", false, fmt.Errorf("fetch %s: not found in offline cache", spec.Pkg)
	}
	var pool *x509.CertPool
	if caFile := os.Getenv("OVID_CA_FILE"); caFile != "" {
		pemData, rerr := os.ReadFile(caFile)
		if rerr != nil {
			return nil, "", false, fmt.Errorf("fetch %s: read OVID_CA_FILE %s: %w", spec.Pkg, caFile, rerr)
		}
		pool = x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemData) {
			return nil, "", false, fmt.Errorf("fetch %s: no certificates in OVID_CA_FILE %s", spec.Pkg, caFile)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.URL, nil)
	if err != nil {
		return nil, "", false, fmt.Errorf("fetch %s: %w", spec.Pkg, err)
	}
	policy := currentFetchPolicy()
	client := &http.Client{
		Transport: fetchTransport(pool, policy),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	if pool != nil {
		defer client.CloseIdleConnections()
	}
	resp, err := fetchResponse(client, req, pool, policy)
	if err != nil {
		return nil, "", false, fmt.Errorf("fetch %s (%s): %w", spec.Pkg, spec.URL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", false, fmt.Errorf("fetch %s (%s): HTTP %d", spec.Pkg, spec.URL, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, fetchMaxBytes+1))
	if err != nil {
		return nil, "", false, fmt.Errorf("fetch %s (%s): %w", spec.Pkg, spec.URL, err)
	}
	if len(body) > fetchMaxBytes {
		return nil, "", false, fmt.Errorf("fetch %s (%s): response exceeds %d bytes", spec.Pkg, spec.URL, fetchMaxBytes)
	}
	got := sha256Hex(body)
	if spec.SHA256 != "" && got != spec.SHA256 {
		return nil, "", false, fmt.Errorf("fetch %s (%s): checksum mismatch: got %s, want %s", spec.Pkg, spec.URL, got, spec.SHA256)
	}
	writeCacheAtomic(filepath.Join(root, ".ovid", "cache", got+".ov"), body)
	return body, got, false, nil
}

// PinModFetches returns modSrc with sha256:<hex> appended to unpinned fetch lines
// whose package appears in hashes, preserving comments and line endings.
func PinModFetches(modSrc []byte, hashes map[string]string) ([]byte, int) {
	lines := strings.SplitAfter(string(modSrc), "\n")
	var out strings.Builder
	pinned := 0
	for _, raw := range lines {
		nl := ""
		line := raw
		if strings.HasSuffix(line, "\n") {
			nl = "\n"
			line = strings.TrimSuffix(line, "\n")
		}
		cr := ""
		if strings.HasSuffix(line, "\r") {
			cr = "\r"
			line = strings.TrimSuffix(line, "\r")
		}
		f := strings.Fields(line)
		if len(f) == 3 && f[0] == "fetch" {
			if sha, ok := hashes[f[1]]; ok && sha != "" {
				out.WriteString(strings.TrimRight(line, " \t"))
				out.WriteString(" sha256:")
				out.WriteString(sha)
				out.WriteString(cr)
				out.WriteString(nl)
				pinned++
				continue
			}
		}
		out.WriteString(raw)
	}
	return []byte(out.String()), pinned
}

func writeCacheAtomic(cachePath string, data []byte) {
	if runtime.GOOS == "wasip1" {
		return
	}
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
