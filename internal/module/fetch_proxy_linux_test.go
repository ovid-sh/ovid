package module

import (
	"bufio"
	"crypto/tls"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Run the client in a fresh process because Go caches environment proxy
// settings and system roots. Linux reads the test CA from SSL_CERT_FILE.
func TestFetchHTTPSProxy(t *testing.T) {
	if os.Getenv("OVID_TEST_PROXY_CLIENT") == "1" {
		for _, scheme := range []string{"http", "https"} {
			t.Run(scheme, func(t *testing.T) {
				spec := FetchSpec{Pkg: "demo", URL: scheme + "://example.com/demo.ov"}
				data, _, _, err := ResolveFetch(t.TempDir(), spec, false)
				if err != nil || string(data) != "demo" {
					t.Fatalf("fetch = %q, %v", data, err)
				}
			})
		}
		return
	}
	for _, tc := range []struct{ proxy, origin tls.CurveID }{
		{tls.X25519, tls.X25519},
		{tls.CurveP384, tls.X25519},
		{tls.CurveP521, tls.X25519},
		{tls.X25519, tls.CurveP384},
		{tls.CurveP384, tls.CurveP521},
	} {
		t.Run(tc.proxy.String()+"_to_"+tc.origin.String(), func(t *testing.T) {
			proxy := httptest.NewUnstartedServer(nil)
			proxy.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.proxy == tls.X25519 && r.TLS.HelloRetryRequest {
					t.Error("proxy did not receive an initial X25519 share")
				}
				if r.Method == http.MethodGet {
					fmt.Fprint(w, "demo")
					return
				}
				if r.Method != http.MethodConnect || r.Host != "example.com:443" {
					http.Error(w, "unexpected CONNECT", 400)
					return
				}
				serveTunneledPackage(t, w, proxy.TLS.Certificates, tc.origin)
			})
			proxy.TLS = &tls.Config{MinVersion: tls.VersionTLS13, CurvePreferences: []tls.CurveID{tc.proxy}}
			proxy.StartTLS()
			defer proxy.Close()
			ca := filepath.Join(t.TempDir(), "ca.pem")
			if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: proxy.Certificate().Raw}), 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestFetchHTTPSProxy$")
			cmd.Env = append(os.Environ(),
				"OVID_TEST_PROXY_CLIENT=1", "GODEBUG=tlsmlkem=0",
				"SSL_CERT_FILE="+ca, "OVID_CA_FILE=",
				"HTTP_PROXY="+proxy.URL, "HTTPS_PROXY="+proxy.URL,
				"NO_PROXY=", "no_proxy=", "REQUEST_METHOD=",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
		})
	}
}

func serveTunneledPackage(t *testing.T, w http.ResponseWriter, certs []tls.Certificate, curve tls.CurveID) {
	t.Helper()
	conn, rw, err := w.(http.Hijacker).Hijack()
	if err != nil {
		t.Error(err)
		return
	}
	defer conn.Close()
	fmt.Fprint(rw, "HTTP/1.1 200 Connection Established\r\n\r\n")
	if err := rw.Flush(); err != nil {
		t.Error(err)
		return
	}
	// Act as the Ovid origin inside the tunnel. Ovid does not support
	// a HelloRetryRequest to obtain an X25519 share.
	origin := tls.Server(conn, &tls.Config{
		Certificates:     certs,
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: []tls.CurveID{curve},
	})
	if err := origin.Handshake(); err != nil {
		// P-384/P-521 origins reject the first, X25519-compatible offer.
		// The subprocess must still fetch the package on its next attempt.
		if curve == tls.X25519 {
			t.Error(err)
		}
		return
	}
	if curve == tls.X25519 && origin.ConnectionState().HelloRetryRequest {
		t.Error("missing initial X25519 share")
	}
	req, err := http.ReadRequest(bufio.NewReader(origin))
	if err != nil {
		t.Error(err)
		return
	}
	req.Body.Close()
	fmt.Fprint(origin, "HTTP/1.1 200 OK\r\nContent-Length: 4\r\nConnection: close\r\n\r\ndemo")
}
