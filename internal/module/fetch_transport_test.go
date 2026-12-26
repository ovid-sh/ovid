package module

import (
	"crypto/tls"
	"crypto/x509"
	"slices"
	"testing"
)

func TestFetchTransport(t *testing.T) {
	for _, pool := range []*x509.CertPool{nil, x509.NewCertPool()} {
		c := fetchTransport(pool).TLSClientConfig
		if c.RootCAs != pool || c.InsecureSkipVerify || !slices.Contains(c.CurvePreferences, tls.X25519) || !slices.Contains(c.CurvePreferences, tls.X25519MLKEM768) {
			t.Fatal("missing root or key exchange configuration")
		}
	}
}
