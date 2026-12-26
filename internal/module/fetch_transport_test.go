package module

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
)

func TestFetchTransport(t *testing.T) {
	for _, tc := range []struct {
		debug        string
		hybrid, secp bool
	}{
		{"tlsmlkem=1,tlssecpmlkem=1", true, true},
		{"tlsmlkem=0", false, false},
		{"tlssecpmlkem=0", true, false},
		{"tlsmlkem=0,tlsmlkem=1", true, true},
		{"tlsmlkem=1,other=0,tlsmlkem=0", false, false},
	} {
		t.Run(tc.debug, func(t *testing.T) {
			t.Setenv("GODEBUG", tc.debug)
			policy := currentFetchPolicy()
			for _, pool := range []*x509.CertPool{nil, x509.NewCertPool()} {
				tr := fetchTransport(pool, policy)
				if pool == nil {
					if tr.Proxy == nil || tr != fetchTransport(nil, policy) {
						t.Fatal("system-root fetches should reuse a proxy-aware transport")
					}
				} else if tr.Proxy != nil || tr == fetchTransport(pool, policy) {
					t.Fatal("custom roots require isolated direct connections")
				}
				c := tr.TLSClientConfig
				if c.RootCAs != pool || c.InsecureSkipVerify {
					t.Fatal("incorrect certificate verification settings")
				}
				for id, want := range map[tls.CurveID]bool{
					tls.X25519:             true,
					tls.X25519MLKEM768:     tc.hybrid,
					tls.SecP256r1MLKEM768:  tc.secp,
					tls.SecP384r1MLKEM1024: tc.secp,
				} {
					if slices.Contains(c.CurvePreferences, id) != want {
						t.Errorf("curve %v: want enabled=%v, got %v", id, want, c.CurvePreferences)
					}
				}
			}
		})
	}
}

func TestResolveFetchReusesConnection(t *testing.T) {
	t.Setenv("OVID_CA_FILE", "")
	peers := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peers <- r.RemoteAddr
		w.Write([]byte("package demo"))
	}))
	defer server.Close()
	root := t.TempDir()
	for _, pkg := range []string{"first", "second"} {
		if _, _, _, err := ResolveFetch(root, FetchSpec{Pkg: pkg, URL: server.URL + "/" + pkg}, false); err != nil {
			t.Fatal(err)
		}
	}
	if a, b := <-peers, <-peers; a != b {
		t.Errorf("expected one TCP connection, got %s and %s", a, b)
	}
}

func TestFetchClassicalGroups(t *testing.T) {
	t.Setenv("GODEBUG", "tlsmlkem=0")
	for _, curve := range []tls.CurveID{tls.X25519, tls.CurveP256, tls.CurveP384, tls.CurveP521} {
		t.Run(curve.String(), func(t *testing.T) {
			var requests, handshakes atomic.Int32
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.URL.Path == "/drop" {
					panic(http.ErrAbortHandler)
				}
				w.Write([]byte("package demo"))
			}))
			server.TLS = &tls.Config{
				MinVersion:       tls.VersionTLS13,
				CurvePreferences: []tls.CurveID{curve},
				GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
					handshakes.Add(1)
					for _, id := range hello.SupportedCurves {
						if id == tls.X25519MLKEM768 || id == tls.SecP256r1MLKEM768 || id == tls.SecP384r1MLKEM1024 {
							t.Errorf("unexpected hybrid group %v", id)
						}
					}
					return nil, nil
				},
			}
			server.StartTLS()
			defer server.Close()
			dir := t.TempDir()
			spec := FetchSpec{Pkg: "demo", URL: server.URL}
			t.Setenv("OVID_CA_FILE", "")
			_, _, _, err := ResolveFetch(dir, spec, false)
			if _, ok := errors.AsType[*tls.CertificateVerificationError](err); !ok {
				t.Fatalf("untrusted server: %v", err)
			}
			want := int32(1)
			if curve == tls.CurveP384 || curve == tls.CurveP521 {
				want = 2
			}
			if got := handshakes.Swap(0); got != want {
				t.Fatalf("untrusted handshakes = %d, want %d", got, want)
			}
			file := filepath.Join(dir, "ca.pem")
			if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("OVID_CA_FILE", file)
			data, _, _, err := ResolveFetch(dir, spec, false)
			if got := handshakes.Load(); got != want {
				t.Fatalf("handshakes = %d, want %d", got, want)
			}
			if err != nil || string(data) != "package demo" || requests.Load() != 1 {
				t.Fatalf("fetch = %q, %v, requests = %d", data, err, requests.Load())
			}

			// A connection loss after the GET must not replay the request.
			spec.URL += "/drop"
			requests.Store(0)
			if _, _, _, err := ResolveFetch(dir, spec, false); err == nil || requests.Load() != 1 {
				t.Fatalf("dropped response: err=%v, requests=%d", err, requests.Load())
			}
		})
	}
}

func TestFetchProxyRejectsUntrustedCertificate(t *testing.T) {
	var hellos atomic.Int32
	proxy := httptest.NewUnstartedServer(nil)
	proxy.TLS = &tls.Config{
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
			hellos.Add(1)
			return nil, nil
		},
	}
	proxy.StartTLS()
	defer proxy.Close()
	conn, err := dialFetchProxy(t.Context(), "tcp", proxy.Listener.Addr().String())
	if conn != nil {
		conn.Close()
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); !ok || hellos.Load() != 1 {
		t.Fatalf("untrusted proxy: %v, handshakes = %d", err, hellos.Load())
	}
}
