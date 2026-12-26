package module

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"slices"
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
			for _, pool := range []*x509.CertPool{nil, x509.NewCertPool()} {
				tr := fetchTransport(pool)
				if pool == nil {
					if tr.Proxy == nil || tr != fetchTransport(nil) {
						t.Fatal("system-root fetches should reuse a proxy-aware transport")
					}
				} else if tr.Proxy != nil || tr == fetchTransport(pool) {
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
