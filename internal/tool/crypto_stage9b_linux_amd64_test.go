package tool

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

const stage9BHarness = `package demo

import ovid/io
import ovid/crypto
import ovid/mem

func hexDig(c i64) i64 {
  if c >= 48 && c <= 57 {
    return c - 48
  }
  if c >= 97 && c <= 102 {
    return (c - 97) + 10
  }
  return (c - 65) + 10
}

func unhex(io *ovid/io.Cap, s bytes) bytes {
  var n i64 = len(s) / 2
  var out bytes = ovid/io.AllocBytes(io, n)
  var i i64 = 0
  while i < n {
    var hi i64 = hexDig(s[i * 2])
    var lo i64 = hexDig(s[(i * 2) + 1])
    store8(ptr(out) + i, (hi << 4) | lo)
    i = i + 1
  }
  return out
}

func toHex(io *ovid/io.Cap, b bytes) bytes {
  var out bytes = ovid/io.AllocBytes(io, len(b) * 2)
  var hc bytes = "0123456789abcdef"
  var i i64 = 0
  while i < len(b) {
    var v i64 = b[i]
    store8(ptr(out) + (i * 2), hc[v >> 4])
    store8(ptr(out) + (i * 2) + 1, hc[v & 15])
    i = i + 1
  }
  return out
}

func printHexRes(io *ovid/io.Cap, data bytes, err i64) i64 {
  var b *ovid/mem.Buf = ovid/mem.New(io, (len(data) * 2) + 48)
  var d i64 = ovid/io.Alloc(io, 32)
  ovid/mem.WBytes(io, b, "{\"hex\":\"")
  ovid/mem.WBytes(io, b, toHex(io, data))
  ovid/mem.WBytes(io, b, "\",\"err\":")
  ovid/mem.WBytes(io, b, bytes(d, ovid/mem.FormatI64(d, err)))
  ovid/mem.WBytes(io, b, "}\n")
  ovid/io.Print(io, ovid/mem.Bytes(b))
  return 0
}

func printBool(io *ovid/io.Cap, ok bool) i64 {
  if ok {
    ovid/io.Print(io, "{\"ok\":true}\n")
  } else {
    ovid/io.Print(io, "{\"ok\":false}\n")
  }
  return 0
}

func main(io *ovid/io.Cap) i64 {
  if ovid/io.Argc(io) < 2 {
    return 64
  }
  var op bytes = ovid/io.Arg(io, 1)
  if ovid/mem.Eq(op, "rand") {
    var a bytes = ovid/io.AllocBytes(io, 32)
    var b bytes = ovid/io.AllocBytes(io, 32)
    if ovid/io.RandomBytes(io, a) != 0 || ovid/io.RandomBytes(io, b) != 0 {
      return 1
    }
    var anyA i64 = 0
    var i i64 = 0
    while i < 32 {
      anyA = anyA | a[i]
      i = i + 1
    }
    if anyA == 0 || ovid/crypto.ConstEq(a, b) {
      return 2
    }
    var now i64 = ovid/io.UnixSec(io)
    var ev bytes, ee i64 = ovid/io.Getenv(io, ovid/io.Arg(io, 2))
    var unset bytes, ue i64 = ovid/io.Getenv(io, "OVID_UNSET_VAR_XYZ")
    if ee != 0 || ue != ovid/io.E_NOENT || len(unset) != 0 {
      return 3
    }
    var out *ovid/mem.Buf = ovid/mem.New(io, 128)
    var nbuf i64 = ovid/io.Alloc(io, 32)
    ovid/mem.WBytes(io, out, "{\"unix\":")
    ovid/mem.WBytes(io, out, bytes(nbuf, ovid/mem.FormatI64(nbuf, now)))
    ovid/mem.WBytes(io, out, ",\"env\":\"")
    ovid/mem.WBytes(io, out, ev)
    ovid/mem.WBytes(io, out, "\"}\n")
    ovid/io.Print(io, ovid/mem.Bytes(out))
    return 0
  }
  if ovid/mem.Eq(op, "x25519") {
    var s bytes = unhex(io, ovid/io.Arg(io, 2))
    var p bytes = unhex(io, ovid/io.Arg(io, 3))
    var res bytes, err i64 = ovid/crypto.X25519(io, s, p)
    return printHexRes(io, res, err)
  }
  if ovid/mem.Eq(op, "x25519_iter") {
    var k bytes = unhex(io, ovid/io.Arg(io, 2))
    var u bytes = unhex(io, ovid/io.Arg(io, 3))
    var i i64 = 0
    while i < 1000 {
      var res bytes, err i64 = ovid/crypto.X25519(io, k, u)
      if err != 0 {
        return printHexRes(io, res, err)
      }
      u = k
      k = res
      i = i + 1
    }
    return printHexRes(io, k, 0)
  }
  if ovid/mem.Eq(op, "p256") {
    var pubRaw bytes = unhex(io, ovid/io.Arg(io, 2))
    var msg bytes = unhex(io, ovid/io.Arg(io, 3))
    var sig bytes = unhex(io, ovid/io.Arg(io, 4))
    var pub *ovid/crypto.P256Pub, pe i64 = ovid/crypto.ParseP256Pub(io, pubRaw)
    if pe != 0 {
      return printBool(io, false)
    }
    return printBool(io, ovid/crypto.P256VerifyDER(io, pub, msg, sig))
  }
  if ovid/mem.Eq(op, "rsa_pkcs1") {
    var n bytes = unhex(io, ovid/io.Arg(io, 2))
    var e bytes = unhex(io, ovid/io.Arg(io, 3))
    var msg bytes = unhex(io, ovid/io.Arg(io, 4))
    var sig bytes = unhex(io, ovid/io.Arg(io, 5))
    var pub *ovid/crypto.RSAPub, pe i64 = ovid/crypto.ParseRSAPub(io, n, e)
    if pe != 0 {
      return printBool(io, false)
    }
    return printBool(io, ovid/crypto.RSAVerifyPKCS1v15SHA256(io, pub, msg, sig))
  }
  if ovid/mem.Eq(op, "rsa_pss") {
    var n bytes = unhex(io, ovid/io.Arg(io, 2))
    var e bytes = unhex(io, ovid/io.Arg(io, 3))
    var msg bytes = unhex(io, ovid/io.Arg(io, 4))
    var sig bytes = unhex(io, ovid/io.Arg(io, 5))
    var pub *ovid/crypto.RSAPub, pe i64 = ovid/crypto.ParseRSAPub(io, n, e)
    if pe != 0 {
      return printBool(io, false)
    }
    return printBool(io, ovid/crypto.RSAVerifyPSSSHA256(io, pub, msg, sig))
  }
  if ovid/mem.Eq(op, "x509") {
    var rootFile bytes = ovid/io.Arg(io, 2)
    var chainFile bytes = ovid/io.Arg(io, 3)
    var host bytes = ovid/io.Arg(io, 4)
    var store *ovid/crypto.TrustStore, se i64 = ovid/crypto.LoadTrustStoreFile(io, rootFile)
    if se != 0 {
      return printBool(io, false)
    }
    var derAll bytes, de i64 = ovid/io.ReadFile(io, chainFile)
    if de != 0 || len(derAll) < 4 {
      return printBool(io, false)
    }
    // Length-prefixed DER blobs: [u32 BE len][der bytes]...
    var pos i64 = 0
    var leaf *ovid/crypto.Cert = 0 as *ovid/crypto.Cert
    var tail *ovid/crypto.Cert = 0 as *ovid/crypto.Cert
    while pos + 4 <= len(derAll) {
      var clen i64 = (((derAll[pos] << 24) | (derAll[pos + 1] << 16)) | (derAll[pos + 2] << 8)) | derAll[pos + 3]
      pos = pos + 4
      if pos + clen > len(derAll) {
        return printBool(io, false)
      }
      var cert *ovid/crypto.Cert, ce i64 = ovid/crypto.ParseCertDER(io, derAll[pos : pos + clen])
      if ce != 0 {
        return printBool(io, false)
      }
      if leaf == 0 as *ovid/crypto.Cert {
        leaf = cert
        tail = cert
      } else {
        ovid/crypto.CertSetNext(tail, cert)
        tail = cert
      }
      pos = pos + clen
    }
    var ve i64 = ovid/crypto.VerifyChain(io, store, leaf, ovid/io.UnixSec(io), host)
    return printBool(io, ve == 0)
  }
  return 64
}
`

func TestStage9BCryptoPrimitives(t *testing.T) {
	dir := mkmod(t, demo(stage9BHarness))
	bin := filepath.Join(t.TempDir(), "s9b")
	var buildOut bytes.Buffer
	if code := Build(dir, bin, &buildOut); code != ExitOK {
		t.Fatalf("build stage9B harness exit=%d:\n%s", code, buildOut.String())
	}
	needExec(t)

	t.Run("random_unix_getenv", func(t *testing.T) {
		cmd := exec.Command(bin, "rand", "OVID_TEST_ENV")
		cmd.Env = append(os.Environ(), "OVID_TEST_ENV=hello_world")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("rand failed: %v\n%s", err, out)
		}
		var r struct {
			Unix int64  `json:"unix"`
			Env  string `json:"env"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(out), &r); err != nil {
			t.Fatalf("bad json %q: %v", out, err)
		}
		now := time.Now().Unix()
		if r.Unix < now-60 || r.Unix > now+60 {
			t.Fatalf("UnixSec=%d too far from %d", r.Unix, now)
		}
		if r.Env != "hello_world" {
			t.Fatalf("Getenv=%q, want hello_world", r.Env)
		}
	})

	t.Run("x25519_rfc7748", func(t *testing.T) {
		runX := func(args ...string) (string, int) {
			out, err := exec.Command(bin, args...).CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
			var r struct {
				Hex string `json:"hex"`
				Err int    `json:"err"`
			}
			if err := json.Unmarshal(bytes.TrimSpace(out), &r); err != nil {
				t.Fatalf("bad json %q: %v", out, err)
			}
			return r.Hex, r.Err
		}
		// RFC 7748 §6.1 Diffie-Hellman test vectors.
		aPriv := "77076d0a7318a57d3c16c17251b26645df4c2f87ebc0992ab177fba51db92c2a"
		aPubWant := "8520f0098930a754748b7ddcb43ef75a0dbf3a0d26381af4eba4a98eaa9b4e6a"
		bPriv := "5dab087e624a8a4b79e17f8b83800ee66f3bb1292618b6fd1c2f8b27ff88e0eb"
		bPubWant := "de9edb7d7b7dc1b4d35b61c2ece435373f8343c85b78674dadfc7e146f882b4f"
		sharedWant := "4a5d9d5ba4ce2de1728e3bf480350f25e07e21c947d19e3376f09b3c1e161742"
		base := "09" + fmt.Sprintf("%062d", 0)

		if got, e := runX("x25519", aPriv, base); e != 0 || got != aPubWant {
			t.Fatalf("Alice pub: got %s (err=%d), want %s", got, e, aPubWant)
		}
		if got, e := runX("x25519", bPriv, base); e != 0 || got != bPubWant {
			t.Fatalf("Bob pub: got %s (err=%d), want %s", got, e, bPubWant)
		}
		if got, e := runX("x25519", aPriv, bPubWant); e != 0 || got != sharedWant {
			t.Fatalf("Alice shared: got %s (err=%d), want %s", got, e, sharedWant)
		}
		if got, e := runX("x25519", bPriv, aPubWant); e != 0 || got != sharedWant {
			t.Fatalf("Bob shared: got %s (err=%d), want %s", got, e, sharedWant)
		}

		// RFC 7748 §5.2 iterative test: 1 and 1000 iterations.
		k0 := "0900000000000000000000000000000000000000000000000000000000000000"
		want1 := "422c8e7a6227d7bca1350b3e2bb7279f7897b87bb6854b783c60e80311ae3079"
		want1000 := "684cf59ba83309552800ef566f2f4d3c1c3887c49360e3875f2eb94d99532c51"
		if got1, e1 := runX("x25519", k0, k0); e1 != 0 || got1 != want1 {
			t.Fatalf("iter1: got %s (err=%d), want %s", got1, e1, want1)
		}
		if got1k, e1k := runX("x25519_iter", k0, k0); e1k != 0 || got1k != want1000 {
			t.Fatalf("iter1000: got %s (err=%d), want %s", got1k, e1k, want1000)
		}

		// All-zero low-order point must be rejected.
		zeroPt := fmt.Sprintf("%064d", 0)
		if _, e := runX("x25519", aPriv, zeroPt); e != -1 {
			t.Fatalf("expected error on low-order point, got %d", e)
		}
	})

	runBool := func(args ...string) bool {
		out, err := exec.Command(bin, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		var r struct {
			OK bool `json:"ok"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(out), &r); err != nil {
			t.Fatalf("bad json %q: %v", out, err)
		}
		return r.OK
	}

	t.Run("ecdsa_p256", func(t *testing.T) {
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		ecdhPub, err := priv.PublicKey.ECDH()
		if err != nil {
			t.Fatal(err)
		}
		pubHex := hex.EncodeToString(ecdhPub.Bytes())
		msg := []byte("Ovid TLS 1.3 handshake transcript message")
		digest := sha256.Sum256(msg)
		sig, err := ecdsa.SignASN1(rand.Reader, priv, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		if !runBool("p256", pubHex, hex.EncodeToString(msg), hex.EncodeToString(sig)) {
			t.Fatal("valid P-256 signature rejected")
		}
		badMsg := append([]byte(nil), msg...)
		badMsg[0] ^= 1
		if runBool("p256", pubHex, hex.EncodeToString(badMsg), hex.EncodeToString(sig)) {
			t.Fatal("tampered message accepted")
		}
		badSig := append([]byte(nil), sig...)
		badSig[len(badSig)-1] ^= 1
		if runBool("p256", pubHex, hex.EncodeToString(msg), hex.EncodeToString(badSig)) {
			t.Fatal("tampered signature accepted")
		}
	})

	t.Run("rsa_2048", func(t *testing.T) {
		priv, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		nHex := hex.EncodeToString(priv.N.Bytes())
		eHex := hex.EncodeToString(big.NewInt(int64(priv.E)).Bytes())
		msg := []byte("RSA PKCS1v15 and PSS test payload")
		digest := sha256.Sum256(msg)

		sig15, err := rsa.SignPKCS1v15(rand.Reader, priv, 5 /* crypto.SHA256 */, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		if !runBool("rsa_pkcs1", nHex, eHex, hex.EncodeToString(msg), hex.EncodeToString(sig15)) {
			t.Fatal("valid RSA PKCS1v15 SHA-256 signature rejected")
		}
		bad15 := append([]byte(nil), sig15...)
		bad15[10] ^= 1
		if runBool("rsa_pkcs1", nHex, eHex, hex.EncodeToString(msg), hex.EncodeToString(bad15)) {
			t.Fatal("tampered RSA PKCS1v15 signature accepted")
		}

		sigPSS, err := rsa.SignPSS(rand.Reader, priv, 5 /* crypto.SHA256 */, digest[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
		if err != nil {
			t.Fatal(err)
		}
		if !runBool("rsa_pss", nHex, eHex, hex.EncodeToString(msg), hex.EncodeToString(sigPSS)) {
			t.Fatal("valid RSA-PSS SHA-256 signature rejected")
		}
		badPSS := append([]byte(nil), sigPSS...)
		badPSS[len(badPSS)-2] ^= 1
		if runBool("rsa_pss", nHex, eHex, hex.EncodeToString(msg), hex.EncodeToString(badPSS)) {
			t.Fatal("tampered RSA-PSS signature accepted")
		}
	})

	t.Run("x509_chains", func(t *testing.T) {
		now := time.Now()
		encodeChain := func(certs ...[]byte) string {
			p := filepath.Join(t.TempDir(), "chain.bin")
			var buf bytes.Buffer
			for _, c := range certs {
				buf.WriteByte(byte(len(c) >> 24))
				buf.WriteByte(byte(len(c) >> 16))
				buf.WriteByte(byte(len(c) >> 8))
				buf.WriteByte(byte(len(c)))
				buf.Write(c)
			}
			os.WriteFile(p, buf.Bytes(), 0o644)
			return p
		}
		writeRootPEM := func(ders ...[]byte) string {
			p := filepath.Join(t.TempDir(), "roots.pem")
			var buf bytes.Buffer
			for _, der := range ders {
				pem.Encode(&buf, &pem.Block{Type: "CERTIFICATE", Bytes: der})
			}
			os.WriteFile(p, buf.Bytes(), 0o644)
			return p
		}

		// Chain 1: ECDSA P-256 Root -> Intermediate -> Leaf (DNS + wildcard + IPv4).
		rootKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		rootTmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(1),
			Subject:               pkix.Name{CommonName: "Ovid Test Root"},
			NotBefore:             now.Add(-time.Hour),
			NotAfter:              now.Add(24 * time.Hour),
			KeyUsage:              x509.KeyUsageCertSign,
			BasicConstraintsValid: true,
			IsCA:                  true,
		}
		rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
		if err != nil {
			t.Fatal(err)
		}
		rootCert, _ := x509.ParseCertificate(rootDER)

		interKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		interTmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(2),
			Subject:               pkix.Name{CommonName: "Ovid Test Intermediate"},
			NotBefore:             now.Add(-time.Hour),
			NotAfter:              now.Add(24 * time.Hour),
			KeyUsage:              x509.KeyUsageCertSign,
			BasicConstraintsValid: true,
			IsCA:                  true,
			MaxPathLen:            0,
			MaxPathLenZero:        true,
		}
		interDER, _ := x509.CreateCertificate(rand.Reader, interTmpl, rootCert, &interKey.PublicKey, rootKey)
		interCert, _ := x509.ParseCertificate(interDER)

		leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		leafTmpl := &x509.Certificate{
			SerialNumber: big.NewInt(3),
			Subject:      pkix.Name{CommonName: "ignored.example.com"},
			NotBefore:    now.Add(-time.Hour),
			NotAfter:     now.Add(24 * time.Hour),
			DNSNames:     []string{"api.ovid.test", "*.sub.ovid.test"},
			IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		}
		leafDER, _ := x509.CreateCertificate(rand.Reader, leafTmpl, interCert, &leafKey.PublicKey, interKey)

		rootPEM := writeRootPEM(rootDER)
		chainFile := encodeChain(leafDER, interDER)

		if !runBool("x509", rootPEM, chainFile, "API.OVID.TEST") {
			t.Fatal("valid DNS SAN failed")
		}
		if !runBool("x509", rootPEM, chainFile, "foo.sub.ovid.test") {
			t.Fatal("valid wildcard SAN failed")
		}
		if !runBool("x509", rootPEM, chainFile, "127.0.0.1") {
			t.Fatal("valid IPv4 SAN failed")
		}
		if runBool("x509", rootPEM, chainFile, "a.b.sub.ovid.test") {
			t.Fatal("multi-label wildcard match should fail")
		}
		if runBool("x509", rootPEM, chainFile, "wrong.ovid.test") {
			t.Fatal("wrong hostname should fail")
		}
		if runBool("x509", rootPEM, chainFile, "127.0.0.2") {
			t.Fatal("wrong IP should fail")
		}

		// Untrusted root.
		otherRootKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		otherRootDER, _ := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &otherRootKey.PublicKey, otherRootKey)
		if runBool("x509", writeRootPEM(otherRootDER), chainFile, "api.ovid.test") {
			t.Fatal("untrusted root should fail")
		}

		// Expired leaf.
		expTmpl := *leafTmpl
		expTmpl.NotBefore = now.Add(-48 * time.Hour)
		expTmpl.NotAfter = now.Add(-1 * time.Hour)
		expDER, _ := x509.CreateCertificate(rand.Reader, &expTmpl, interCert, &leafKey.PublicKey, interKey)
		if runBool("x509", rootPEM, encodeChain(expDER, interDER), "api.ovid.test") {
			t.Fatal("expired certificate should fail")
		}

		// Intermediate without IsCA must be rejected.
		nonCAInter := *interTmpl
		nonCAInter.IsCA = false
		nonCAInter.MaxPathLen = -1
		nonCAInter.MaxPathLenZero = false
		nonCAInter.KeyUsage = x509.KeyUsageDigitalSignature
		nonCADER, err := x509.CreateCertificate(rand.Reader, &nonCAInter, rootCert, &interKey.PublicKey, rootKey)
		if err != nil {
			t.Fatal(err)
		}
		nonCAParsed, err := x509.ParseCertificate(nonCADER)
		if err != nil {
			t.Fatal(err)
		}
		badLeafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, nonCAParsed, &leafKey.PublicKey, interKey)
		if err != nil {
			t.Fatal(err)
		}
		if runBool("x509", rootPEM, encodeChain(badLeafDER, nonCADER), "api.ovid.test") {
			t.Fatal("non-CA intermediate should fail")
		}

		// Not-yet-valid leaf.
		futTmpl := *leafTmpl
		futTmpl.NotBefore = now.Add(2 * time.Hour)
		futTmpl.NotAfter = now.Add(24 * time.Hour)
		futDER, err := x509.CreateCertificate(rand.Reader, &futTmpl, interCert, &leafKey.PublicKey, interKey)
		if err != nil {
			t.Fatal(err)
		}
		if runBool("x509", rootPEM, encodeChain(futDER, interDER), "api.ovid.test") {
			t.Fatal("not-yet-valid certificate should fail")
		}

		// Tampered leaf signature byte.
		tamperedLeaf := append([]byte(nil), leafDER...)
		tamperedLeaf[len(tamperedLeaf)-1] ^= 1
		if runBool("x509", rootPEM, encodeChain(tamperedLeaf, interDER), "api.ovid.test") {
			t.Fatal("tampered certificate signature should fail")
		}

		// Chain 2: RSA-2048 self-signed leaf directly in TrustStore and RSA Root -> Leaf.
		rsaRootKey, _ := rsa.GenerateKey(rand.Reader, 2048)
		rsaRootTmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(10),
			Subject:               pkix.Name{CommonName: "RSA Root"},
			NotBefore:             now.Add(-time.Hour),
			NotAfter:              now.Add(24 * time.Hour),
			KeyUsage:              x509.KeyUsageCertSign,
			BasicConstraintsValid: true,
			IsCA:                  true,
			SignatureAlgorithm:    x509.SHA256WithRSAPSS,
		}
		rsaRootDER, _ := x509.CreateCertificate(rand.Reader, rsaRootTmpl, rsaRootTmpl, &rsaRootKey.PublicKey, rsaRootKey)
		rsaRootCert, _ := x509.ParseCertificate(rsaRootDER)

		rsaLeafKey, _ := rsa.GenerateKey(rand.Reader, 2048)
		rsaLeafTmpl := &x509.Certificate{
			SerialNumber:       big.NewInt(11),
			Subject:            pkix.Name{CommonName: "localhost"},
			NotBefore:          now.Add(-time.Hour),
			NotAfter:           now.Add(24 * time.Hour),
			IPAddresses:        []net.IP{net.IPv4(127, 0, 0, 1)},
			DNSNames:           []string{"localhost"},
			SignatureAlgorithm: x509.SHA256WithRSA,
		}
		rsaLeafDER, _ := x509.CreateCertificate(rand.Reader, rsaLeafTmpl, rsaRootCert, &rsaLeafKey.PublicKey, rsaRootKey)
		if !runBool("x509", writeRootPEM(rsaRootDER), encodeChain(rsaLeafDER), "127.0.0.1") {
			t.Fatal("valid RSA-PSS root + RSA leaf failed")
		}
	})
}
