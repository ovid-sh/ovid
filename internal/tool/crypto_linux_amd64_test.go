package tool

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const cryptoHarness = `package demo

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
  var hexchars bytes = "0123456789abcdef"
  var i i64 = 0
  while i < len(b) {
    var v i64 = b[i]
    store8(ptr(out) + (i * 2), hexchars[v >> 4])
    store8(ptr(out) + (i * 2) + 1, hexchars[v & 15])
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

func main(io *ovid/io.Cap) i64 {
  if ovid/io.Argc(io) < 2 {
    return 64
  }
  var op bytes = ovid/io.Arg(io, 1)
  if ovid/mem.Eq(op, "sha256") {
    var msg bytes = ovid/io.Arg(io, 2)
    var hexStr bytes = ovid/crypto.SHA256Hex(io, msg)
    var raw bytes = ovid/crypto.SHA256(io, msg)
    if !ovid/crypto.ConstEq(hexStr, toHex(io, raw)) {
      return 2
    }
    return printHexRes(io, raw, 0)
  }
  if ovid/mem.Eq(op, "hmac") {
    var k bytes = unhex(io, ovid/io.Arg(io, 2))
    var m bytes = unhex(io, ovid/io.Arg(io, 3))
    return printHexRes(io, ovid/crypto.HMACSHA256(io, k, m), 0)
  }
  if ovid/mem.Eq(op, "hkdf") {
    var salt bytes = unhex(io, ovid/io.Arg(io, 2))
    var ikm bytes = unhex(io, ovid/io.Arg(io, 3))
    var info bytes = unhex(io, ovid/io.Arg(io, 4))
    var prk bytes = ovid/crypto.HKDFExtract(io, salt, ikm)
    var okm bytes, oe i64 = ovid/crypto.HKDFExpand(io, prk, info, 42)
    if oe != 0 {
      return printHexRes(io, okm, oe)
    }
    var both *ovid/mem.Buf = ovid/mem.New(io, 80)
    ovid/mem.WBytes(io, both, prk)
    ovid/mem.WBytes(io, both, okm)
    return printHexRes(io, ovid/mem.Bytes(both), 0)
  }
  if ovid/mem.Eq(op, "seal") {
    var k bytes = unhex(io, ovid/io.Arg(io, 2))
    var nonce bytes = unhex(io, ovid/io.Arg(io, 3))
    var aad bytes = unhex(io, ovid/io.Arg(io, 4))
    var pt bytes = unhex(io, ovid/io.Arg(io, 5))
    var a *ovid/crypto.ChaCha20Poly1305, ne i64 = ovid/crypto.NewChaCha20Poly1305(io, k)
    if ne != 0 {
      return printHexRes(io, pt[0:0], ne)
    }
    a = ovid/crypto.WithAAD(io, a, aad)
    var sealed bytes, se i64 = ovid/crypto.Seal(io, a, nonce, pt)
    return printHexRes(io, sealed, se)
  }
  if ovid/mem.Eq(op, "open") {
    var k bytes = unhex(io, ovid/io.Arg(io, 2))
    var nonce bytes = unhex(io, ovid/io.Arg(io, 3))
    var aad bytes = unhex(io, ovid/io.Arg(io, 4))
    var sealed bytes = unhex(io, ovid/io.Arg(io, 5))
    var a *ovid/crypto.ChaCha20Poly1305, ne i64 = ovid/crypto.NewChaCha20Poly1305(io, k)
    if ne != 0 {
      return printHexRes(io, sealed[0:0], ne)
    }
    a = ovid/crypto.WithAAD(io, a, aad)
    var pt bytes, oe i64 = ovid/crypto.Open(io, a, nonce, sealed)
    return printHexRes(io, pt, oe)
  }
  if ovid/mem.Eq(op, "eq") {
    var a bytes = ovid/io.Arg(io, 2)
    var b bytes = ovid/io.Arg(io, 3)
    if ovid/crypto.ConstEq(a, b) {
      ovid/io.Print(io, "{\"eq\":true}\n")
    } else {
      ovid/io.Print(io, "{\"eq\":false}\n")
    }
    return 0
  }
  return 64
}
`

func TestCryptoRFCVectors(t *testing.T) {
	dir := mkmod(t, demo(cryptoHarness))
	bin := filepath.Join(t.TempDir(), "crypto")
	var buildOut bytes.Buffer
	if code := Build(dir, bin, &buildOut); code != ExitOK {
		t.Fatalf("build crypto harness exit=%d:\n%s", code, buildOut.String())
	}
	needExec(t)

	runOp := func(t *testing.T, args ...string) (string, int) {
		t.Helper()
		out, err := exec.Command(bin, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v failed: %v\n%s", args, err, out)
		}
		var r struct {
			Hex string `json:"hex"`
			Err int    `json:"err"`
		}
		if jerr := json.Unmarshal(bytes.TrimSpace(out), &r); jerr != nil {
			t.Fatalf("invalid json %q: %v", out, jerr)
		}
		return r.Hex, r.Err
	}

	t.Run("sha256_fips180_4", func(t *testing.T) {
		cases := []struct{ in, want string }{
			{"", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
			{"abc", "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"},
			{"abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq", "248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1"},
		}
		for _, tc := range cases {
			got, e := runOp(t, "sha256", tc.in)
			if e != 0 || got != tc.want {
				t.Fatalf("sha256(%q): got %s (err=%d), want %s", tc.in, got, e, tc.want)
			}
		}
	})

	t.Run("hmac_sha256_rfc4231", func(t *testing.T) {
		cases := []struct{ keyHex, msgHex, want string }{
			// RFC 4231 Test Case 1
			{strings.Repeat("0b", 20), hex.EncodeToString([]byte("Hi There")), "b0344c61d8db38535ca8afceaf0bf12b881dc200c9833da726e9376c2e32cff7"},
			// RFC 4231 Test Case 2 ("Jefe" / "what do ya want for nothing?")
			{hex.EncodeToString([]byte("Jefe")), hex.EncodeToString([]byte("what do ya want for nothing?")), "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843"},
			// RFC 4231 Test Case 3
			{strings.Repeat("aa", 20), strings.Repeat("dd", 50), "773ea91e36800e46854db8ebd09181a72959098b3ef8c122d9635514ced565fe"},
			// RFC 4231 Test Case 6 (131-byte key > 64-byte block size)
			{strings.Repeat("aa", 131), hex.EncodeToString([]byte("Test Using Larger Than Block-Size Key - Hash Key First")), "60e431591ee0b67f0d8a26aacbf5b77f8e0bc6213728c5140546040f0ee37f54"},
		}
		for i, tc := range cases {
			got, e := runOp(t, "hmac", tc.keyHex, tc.msgHex)
			if e != 0 || got != tc.want {
				t.Fatalf("rfc4231 case %d: got %s (err=%d), want %s", i+1, got, e, tc.want)
			}
		}
	})

	t.Run("hkdf_sha256_rfc5869", func(t *testing.T) {
		// RFC 5869 Appendix A.1
		ikm1 := strings.Repeat("0b", 22)
		salt1 := "000102030405060708090a0b0c"
		info1 := "f0f1f2f3f4f5f6f7f8f9"
		wantPRK1 := "077709362c2e32df0ddc3f0dc47bba6390b6c73bb50f9c3122ec844ad7c2b3e5"
		wantOKM1 := "3cb25f25faacd57a90434f64d0362f2a2d2d0a90cf1a5a4c5db02d56ecc4c5bf34007208d5b887185865"
		got1, e1 := runOp(t, "hkdf", salt1, ikm1, info1)
		if e1 != 0 || got1 != wantPRK1+wantOKM1 {
			t.Fatalf("rfc5869 A.1: got %s (err=%d), want %s", got1, e1, wantPRK1+wantOKM1)
		}

		// RFC 5869 Appendix A.3 (empty salt and info)
		wantPRK3 := "19ef24a32c717b167f33a91d6f648bdf96596776afdb6377ac434c1c293ccb04"
		wantOKM3 := "8da4e775a563c18f715f802a063c5a31b8a11f5c5ee1879ec3454e5f3c738d2d9d201395faa4b61a96c8"
		got3, e3 := runOp(t, "hkdf", "", ikm1, "")
		if e3 != 0 || got3 != wantPRK3+wantOKM3 {
			t.Fatalf("rfc5869 A.3: got %s (err=%d), want %s", got3, e3, wantPRK3+wantOKM3)
		}
	})

	t.Run("chacha20_poly1305_rfc8439", func(t *testing.T) {
		// RFC 8439 §2.8.2 Sunscreen vector
		key := "808182838485868788898a8b8c8d8e8f909192939495969798999a9b9c9d9e9f"
		nonce := "070000004041424344454647"
		aad := "50515253c0c1c2c3c4c5c6c7"
		pt := hex.EncodeToString([]byte("Ladies and Gentlemen of the class of '99: If I could offer you only one tip for the future, sunscreen would be it."))
		wantCT := "d31a8d34648e60db7b86afbc53ef7ec2a4aded51296e08fea9e2b5a736ee62d63dbea45e8ca9671282fafb69da92728b1a71de0a9e060b2905d6a5b67ecd3b3692ddbd7f2d778b8c9803aee328091b58fab324e4fad675945585808b4831d7bc3ff4def08e4b7a9de576d26586cec64b6116"
		wantTag := "1ae10b594f09e26a7e902ecbd0600691"

		gotSealed, se := runOp(t, "seal", key, nonce, aad, pt)
		if se != 0 || gotSealed != wantCT+wantTag {
			t.Fatalf("rfc8439 seal: err=%d\ngot:  %s\nwant: %s", se, gotSealed, wantCT+wantTag)
		}

		gotPT, oe := runOp(t, "open", key, nonce, aad, gotSealed)
		if oe != 0 || gotPT != pt {
			t.Fatalf("rfc8439 open: err=%d\ngot:  %s\nwant: %s", oe, gotPT, pt)
		}

		// Tamper checks: corrupt tag, corrupt ciphertext, wrong AAD, wrong nonce, short input.
		raw, _ := hex.DecodeString(gotSealed)
		badTag := append([]byte{}, raw...)
		badTag[len(badTag)-1] ^= 1
		if _, err := runOp(t, "open", key, nonce, aad, hex.EncodeToString(badTag)); err != -1 {
			t.Fatalf("expected open failure on tampered tag, got %d", err)
		}
		badCT := append([]byte{}, raw...)
		badCT[0] ^= 1
		if _, err := runOp(t, "open", key, nonce, aad, hex.EncodeToString(badCT)); err != -1 {
			t.Fatalf("expected open failure on tampered ct, got %d", err)
		}
		if _, err := runOp(t, "open", key, nonce, "5051", gotSealed); err != -1 {
			t.Fatalf("expected open failure on wrong AAD, got %d", err)
		}
		if _, err := runOp(t, "open", key, "070000004041424344454648", aad, gotSealed); err != -1 {
			t.Fatalf("expected open failure on wrong nonce, got %d", err)
		}
		if _, err := runOp(t, "open", key, nonce, aad, "00112233"); err != -1 {
			t.Fatalf("expected open failure on short input, got %d", err)
		}
	})

	t.Run("const_eq", func(t *testing.T) {
		for _, tc := range []struct {
			a, b string
			want bool
		}{
			{"secret", "secret", true},
			{"secret", "secreX", false},
			{"secret", "secret2", false},
		} {
			out, err := exec.Command(bin, "eq", tc.a, tc.b).CombinedOutput()
			if err != nil {
				t.Fatalf("eq %q %q: %v\n%s", tc.a, tc.b, err, out)
			}
			var r struct {
				Eq bool `json:"eq"`
			}
			if jerr := json.Unmarshal(bytes.TrimSpace(out), &r); jerr != nil || r.Eq != tc.want {
				t.Fatalf("eq(%q, %q): got %s, want %v", tc.a, tc.b, out, tc.want)
			}
		}
	})
}
