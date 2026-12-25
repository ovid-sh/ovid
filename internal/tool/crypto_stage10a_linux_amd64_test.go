package tool

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha512"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

const stage10AHarness = `package demo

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
  if ovid/mem.Eq(op, "sha512") {
    var msg bytes = unhex(io, ovid/io.Arg(io, 2))
    return printHexRes(io, ovid/crypto.SHA512(io, msg), 0)
  }
  if ovid/mem.Eq(op, "gcm_seal") {
    var key bytes = unhex(io, ovid/io.Arg(io, 2))
    var nonce bytes = unhex(io, ovid/io.Arg(io, 3))
    var aad bytes = unhex(io, ovid/io.Arg(io, 4))
    var pt bytes = unhex(io, ovid/io.Arg(io, 5))
    var g *ovid/crypto.AES128GCM, ge i64 = ovid/crypto.NewAES128GCM(io, key)
    if ge != 0 {
      return printHexRes(io, pt[0:0], ge)
    }
    g = ovid/crypto.GCMWithAAD(io, g, aad)
    var out bytes, se i64 = ovid/crypto.GCMSeal(io, g, nonce, pt)
    return printHexRes(io, out, se)
  }
  if ovid/mem.Eq(op, "gcm_open") {
    var key bytes = unhex(io, ovid/io.Arg(io, 2))
    var nonce bytes = unhex(io, ovid/io.Arg(io, 3))
    var aad bytes = unhex(io, ovid/io.Arg(io, 4))
    var sealed bytes = unhex(io, ovid/io.Arg(io, 5))
    var g *ovid/crypto.AES128GCM, ge i64 = ovid/crypto.NewAES128GCM(io, key)
    if ge != 0 {
      return printHexRes(io, sealed[0:0], ge)
    }
    g = ovid/crypto.GCMWithAAD(io, g, aad)
    var pt bytes, oe i64 = ovid/crypto.GCMOpen(io, g, nonce, sealed)
    return printHexRes(io, pt, oe)
  }
  if ovid/mem.Eq(op, "ed_sign") {
    var seed bytes = unhex(io, ovid/io.Arg(io, 2))
    var msg bytes = unhex(io, ovid/io.Arg(io, 3))
    var priv *ovid/crypto.Ed25519Priv, pe i64 = ovid/crypto.NewEd25519Priv(io, seed)
    if pe != 0 {
      return printHexRes(io, seed[0:0], pe)
    }
    var pub bytes = ovid/crypto.Ed25519PubBytes(priv)
    var sig bytes = ovid/crypto.Ed25519Sign(io, priv, msg)
    var both *ovid/mem.Buf = ovid/mem.New(io, 96)
    ovid/mem.WBytes(io, both, pub)
    ovid/mem.WBytes(io, both, sig)
    return printHexRes(io, ovid/mem.Bytes(both), 0)
  }
  if ovid/mem.Eq(op, "ed_verify") {
    var pubRaw bytes = unhex(io, ovid/io.Arg(io, 2))
    var msg bytes = unhex(io, ovid/io.Arg(io, 3))
    var sig bytes = unhex(io, ovid/io.Arg(io, 4))
    var pub *ovid/crypto.Ed25519Pub, pe i64 = ovid/crypto.ParseEd25519Pub(io, pubRaw)
    if pe != 0 {
      return printBool(io, false)
    }
    return printBool(io, ovid/crypto.Ed25519Verify(io, pub, msg, sig))
  }
  if ovid/mem.Eq(op, "x509") {
    var rootFile bytes = ovid/io.Arg(io, 2)
    var leafFile bytes = ovid/io.Arg(io, 3)
    var host bytes = ovid/io.Arg(io, 4)
    var store *ovid/crypto.TrustStore, se i64 = ovid/crypto.LoadTrustStoreFile(io, rootFile)
    if se != 0 {
      return printBool(io, false)
    }
    var leafDER bytes, le i64 = ovid/io.ReadFile(io, leafFile)
    if le != 0 {
      return printBool(io, false)
    }
    var leaf *ovid/crypto.Cert, ce i64 = ovid/crypto.ParseCertDER(io, leafDER)
    if ce != 0 {
      return printBool(io, false)
    }
    return printBool(io, ovid/crypto.VerifyChain(io, store, leaf, ovid/io.UnixSec(io), host) == 0)
  }
  return 64
}
`

func TestStage10ACryptoPrimitives(t *testing.T) {
	dir := mkmod(t, demo(stage10AHarness))
	bin := filepath.Join(t.TempDir(), "s10a")
	var buildOut bytes.Buffer
	if code := Build(dir, bin, &buildOut); code != ExitOK {
		t.Fatalf("build stage10A harness exit=%d:\n%s", code, buildOut.String())
	}
	needExec(t)

	runHex := func(args ...string) (string, int) {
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

	t.Run("sha512_fips180_4", func(t *testing.T) {
		for _, msg := range [][]byte{
			[]byte(""),
			[]byte("abc"),
			bytes.Repeat([]byte("OvidSHA512"), 15), // 150 bytes (> 128-byte block)
		} {
			got, e := runHex("sha512", hex.EncodeToString(msg))
			sum := sha512.Sum512(msg)
			want := hex.EncodeToString(sum[:])
			if e != 0 || got != want {
				t.Fatalf("sha512(len=%d): got %s (err=%d), want %s", len(msg), got, e, want)
			}
		}
	})

	t.Run("aes128_gcm_interop", func(t *testing.T) {
		key := make([]byte, 16)
		nonce := make([]byte, 12)
		rand.Read(key)
		rand.Read(nonce)
		aad := []byte{0x17, 0x03, 0x03, 0x00, 0x35}
		pt := []byte("GET /tls13 HTTP/1.1\r\nHost: example.com\r\n\r\n\x17")

		blk, _ := aes.NewCipher(key)
		gcm, _ := cipher.NewGCM(blk)
		wantSealed := gcm.Seal(nil, nonce, pt, aad)

		gotSealed, se := runHex("gcm_seal", hex.EncodeToString(key), hex.EncodeToString(nonce), hex.EncodeToString(aad), hex.EncodeToString(pt))
		if se != 0 || gotSealed != hex.EncodeToString(wantSealed) {
			t.Fatalf("gcm_seal: got %s (err=%d), want %x", gotSealed, se, wantSealed)
		}

		gotPT, oe := runHex("gcm_open", hex.EncodeToString(key), hex.EncodeToString(nonce), hex.EncodeToString(aad), gotSealed)
		if oe != 0 || gotPT != hex.EncodeToString(pt) {
			t.Fatalf("gcm_open: got %s (err=%d), want %x", gotPT, oe, pt)
		}

		// Empty plaintext (GMAC mode).
		wantEmpty := gcm.Seal(nil, nonce, nil, aad)
		gotEmpty, ee := runHex("gcm_seal", hex.EncodeToString(key), hex.EncodeToString(nonce), hex.EncodeToString(aad), "")
		if ee != 0 || gotEmpty != hex.EncodeToString(wantEmpty) {
			t.Fatalf("gcm_seal empty: got %s (err=%d), want %x", gotEmpty, ee, wantEmpty)
		}

		// Negative tests: tampered tag, tampered ct, wrong AAD, wrong nonce, short input.
		badTag := append([]byte(nil), wantSealed...)
		badTag[len(badTag)-1] ^= 1
		if _, e := runHex("gcm_open", hex.EncodeToString(key), hex.EncodeToString(nonce), hex.EncodeToString(aad), hex.EncodeToString(badTag)); e != -1 {
			t.Fatalf("tampered tag expected -1, got %d", e)
		}
		badCT := append([]byte(nil), wantSealed...)
		badCT[0] ^= 1
		if _, e := runHex("gcm_open", hex.EncodeToString(key), hex.EncodeToString(nonce), hex.EncodeToString(aad), hex.EncodeToString(badCT)); e != -1 {
			t.Fatalf("tampered ct expected -1, got %d", e)
		}
		if _, e := runHex("gcm_open", hex.EncodeToString(key), hex.EncodeToString(nonce), "0011", gotSealed); e != -1 {
			t.Fatalf("wrong AAD expected -1, got %d", e)
		}
		badNonce := append([]byte(nil), nonce...)
		badNonce[11] ^= 1
		if _, e := runHex("gcm_open", hex.EncodeToString(key), hex.EncodeToString(badNonce), hex.EncodeToString(aad), gotSealed); e != -1 {
			t.Fatalf("wrong nonce expected -1, got %d", e)
		}
		if _, e := runHex("gcm_open", hex.EncodeToString(key), hex.EncodeToString(nonce), hex.EncodeToString(aad), "010203"); e != -1 {
			t.Fatalf("short input expected -1, got %d", e)
		}
	})

	t.Run("ed25519_rfc8032_and_go_interop", func(t *testing.T) {
		// Go cross-sign & cross-verify.
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		seed := priv.Seed()
		msg := []byte("TLS 1.3, server CertificateVerify\x00" + "transcript-digest")

		outHex, se := runHex("ed_sign", hex.EncodeToString(seed), hex.EncodeToString(msg))
		if se != 0 || len(outHex) != (32+64)*2 {
			t.Fatalf("ed_sign failed: err=%d out=%s", se, outHex)
		}
		outBytes, _ := hex.DecodeString(outHex)
		ovidPub, ovidSig := outBytes[:32], outBytes[32:]
		if !bytes.Equal(ovidPub, pub) {
			t.Fatalf("derived Ed25519 public key mismatch: got %x, want %x", ovidPub, pub)
		}
		goSig := ed25519.Sign(priv, msg)
		if !bytes.Equal(ovidSig, goSig) {
			t.Fatalf("deterministic Ed25519 signature mismatch:\ngot:  %x\nwant: %x", ovidSig, goSig)
		}
		if !ed25519.Verify(pub, msg, ovidSig) {
			t.Fatal("Go failed to verify Ovid Ed25519 signature")
		}
		if !runBool("ed_verify", hex.EncodeToString(pub), hex.EncodeToString(msg), hex.EncodeToString(goSig)) {
			t.Fatal("Ovid failed to verify Go Ed25519 signature")
		}

		// Tamper & non-canonical S malleability checks.
		badSig := append([]byte(nil), goSig...)
		badSig[63] ^= 1
		if runBool("ed_verify", hex.EncodeToString(pub), hex.EncodeToString(msg), hex.EncodeToString(badSig)) {
			t.Fatal("tampered Ed25519 sig accepted")
		}
		nonCanonS := append([]byte(nil), goSig...)
		// Set S = L (non-canonical): L in little endian
		canonL := []byte{0xed, 0xd3, 0xf5, 0x5c, 0x1a, 0x63, 0x12, 0x58, 0xd6, 0x9c, 0xf7, 0xa2, 0xde, 0xf9, 0xde, 0x14,
			0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x10}
		copy(nonCanonS[32:], canonL)
		if runBool("ed_verify", hex.EncodeToString(pub), hex.EncodeToString(msg), hex.EncodeToString(nonCanonS)) {
			t.Fatal("non-canonical S >= L accepted")
		}
	})

	t.Run("x509_ed25519_chain", func(t *testing.T) {
		now := time.Now()
		rootPub, rootPriv, _ := ed25519.GenerateKey(rand.Reader)
		rootTmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(1),
			Subject:               pkix.Name{CommonName: "Ed25519 Root"},
			NotBefore:             now.Add(-time.Hour),
			NotAfter:              now.Add(24 * time.Hour),
			KeyUsage:              x509.KeyUsageCertSign,
			BasicConstraintsValid: true,
			IsCA:                  true,
		}
		rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, rootPub, rootPriv)
		if err != nil {
			t.Fatal(err)
		}
		rootCert, _ := x509.ParseCertificate(rootDER)

		leafPub, _, _ := ed25519.GenerateKey(rand.Reader)
		leafTmpl := &x509.Certificate{
			SerialNumber: big.NewInt(2),
			Subject:      pkix.Name{CommonName: "ed.ovid.test"},
			NotBefore:    now.Add(-time.Hour),
			NotAfter:     now.Add(24 * time.Hour),
			DNSNames:     []string{"ed.ovid.test"},
			IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		}
		leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, rootCert, leafPub, rootPriv)
		if err != nil {
			t.Fatal(err)
		}

		rootPEMPath := filepath.Join(t.TempDir(), "root.pem")
		var pemBuf bytes.Buffer
		pem.Encode(&pemBuf, &pem.Block{Type: "CERTIFICATE", Bytes: rootDER})
		os.WriteFile(rootPEMPath, pemBuf.Bytes(), 0o644)

		leafPath := filepath.Join(t.TempDir(), "leaf.der")
		os.WriteFile(leafPath, leafDER, 0o644)

		if !runBool("x509", rootPEMPath, leafPath, "ed.ovid.test") {
			t.Fatal("valid Ed25519 Root -> Leaf chain rejected")
		}
		if !runBool("x509", rootPEMPath, leafPath, "127.0.0.1") {
			t.Fatal("valid Ed25519 IPv4 SAN rejected")
		}
		if runBool("x509", rootPEMPath, leafPath, "wrong.ovid.test") {
			t.Fatal("wrong Ed25519 hostname accepted")
		}
	})
}
