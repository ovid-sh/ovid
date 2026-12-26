package tool

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const tlsServerEchoHarness = `package demo

import ovid/io
import ovid/tls
import ovid/mem
import ovid/crypto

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
    store8(ptr(out) + i, (hexDig(s[i * 2]) << 4) | hexDig(s[(i * 2) + 1]))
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

func serveLoop(io *ovid/io.Cap, certFile bytes, keyFile bytes, preferChaCha bool) i64 {
  var sc *ovid/tls.ServerConfig = ovid/tls.NewServerConfig(io)
  if ovid/tls.SetServerCertFiles(io, sc, certFile, keyFile) != 0 {
    return 2
  }
  ovid/tls.SetServerALPN(io, sc, "ovid-echo")
  ovid/tls.SetServerPreferChaCha(sc, preferChaCha)

  var l *ovid/io.Listener, le i64 = ovid/io.ListenTCP4(io, ovid/io.IPv4(127, 0, 0, 1), 0, 64)
  if le != 0 {
    return 3
  }
  var b *ovid/mem.Buf = ovid/mem.New(io, 64)
  var nb i64 = ovid/io.Alloc(io, 32)
  ovid/mem.WBytes(io, b, "LISTENING 127.0.0.1:")
  ovid/mem.WBytes(io, b, bytes(nb, ovid/mem.FormatI64(nb, ovid/io.ListenerPort(l))))
  ovid/mem.WBytes(io, b, "\n")
  ovid/io.Print(io, ovid/mem.Bytes(b))

  var mark *ovid/io.HeapMark = ovid/io.MarkHeap(io)
  while true {
    var conn *ovid/io.Conn, ae i64 = ovid/io.AcceptTCP4(io, l, 15000)
    if ae == 0 {
      var tc *ovid/tls.Conn, te i64 = ovid/tls.Accept(io, conn, sc, 5000)
      if te == 0 {
        var hdr bytes = ovid/io.AllocBytes(io, 4)
        var nread i64 = 0
        var ok bool = true
        while nread < 4 && ok {
          var rn i64, re i64 = ovid/tls.Read(io, tc, hdr[nread:4], 5000)
          if re != 0 || rn == 0 {
            ok = false
          } else {
            nread = nread + rn
          }
        }
        if ok {
          var msgLen i64 = (((hdr[0] << 24) | (hdr[1] << 16)) | (hdr[2] << 8)) | hdr[3]
          if msgLen >= 0 && msgLen <= 131072 {
            var body bytes = ovid/io.AllocBytes(io, msgLen)
            var got i64 = 0
            while got < msgLen && ok {
              var rn2 i64, re2 i64 = ovid/tls.Read(io, tc, body[got:msgLen], 5000)
              if re2 != 0 || rn2 == 0 {
                ok = false
              } else {
                got = got + rn2
              }
            }
            if ok {
              var wn i64, we i64 = ovid/tls.Write(io, tc, body, 5000)
            }
          }
        }
        ovid/tls.Close(io, tc)
      } else {
        ovid/io.ConnClose(conn)
      }
    }
    ovid/io.ResetHeap(io, mark)
  }
  return 0
}

func runClient(io *ovid/io.Cap, port i64, rootFile bytes, msgHex bytes) i64 {
  var conn *ovid/io.Conn, ce i64 = ovid/io.ConnectTCP4(io, ovid/io.IPv4(127, 0, 0, 1), port, 5000)
  if ce != 0 {
    return 10
  }
  var cfg *ovid/tls.Config = ovid/tls.NewConfig(io)
  if ovid/tls.SetConfigRootFile(io, cfg, rootFile) != 0 {
    ovid/io.ConnClose(conn)
    return 11
  }
  ovid/tls.SetConfigALPN(io, cfg, "ovid-echo")
  var tc *ovid/tls.Conn, te i64 = ovid/tls.Handshake(io, conn, cfg, "localhost", 5000)
  if te != 0 {
    ovid/io.ConnClose(conn)
    return 12
  }
  var msg bytes = unhex(io, msgHex)
  var hdr bytes = ovid/io.AllocBytes(io, 4)
  var n i64 = len(msg)
  store8(ptr(hdr), (n >> 24) & 255)
  store8(ptr(hdr) + 1, (n >> 16) & 255)
  store8(ptr(hdr) + 2, (n >> 8) & 255)
  store8(ptr(hdr) + 3, n & 255)
  var wn1 i64, w1 i64 = ovid/tls.Write(io, tc, hdr, 5000)
  var wn2 i64, w2 i64 = ovid/tls.Write(io, tc, msg, 5000)
  if w1 != 0 || w2 != 0 {
    ovid/tls.Close(io, tc)
    return 13
  }
  var echo bytes = ovid/io.AllocBytes(io, n)
  var got i64 = 0
  while got < n {
    var rn i64, re i64 = ovid/tls.Read(io, tc, echo[got:n], 5000)
    if re != 0 || rn == 0 {
      ovid/tls.Close(io, tc)
      return 14
    }
    got = got + rn
  }
  ovid/tls.Close(io, tc)
  if !ovid/crypto.ConstEq(echo, msg) {
    return 15
  }
  ovid/io.Print(io, "MUTUAL_OK\n")
  return 0
}

func main(io *ovid/io.Cap) i64 {
  if ovid/io.Argc(io) < 2 {
    return 64
  }
  var op bytes = ovid/io.Arg(io, 1)
  if ovid/mem.Eq(op, "p256_sign") {
    var privRaw bytes = unhex(io, ovid/io.Arg(io, 2))
    var msg bytes = unhex(io, ovid/io.Arg(io, 3))
    var pk *ovid/crypto.P256Priv, pe i64 = ovid/crypto.ParseP256Priv(io, privRaw)
    if pe != 0 {
      return 2
    }
    var sig bytes, se i64 = ovid/crypto.P256SignDER(io, pk, msg)
    if se != 0 {
      return 3
    }
    ovid/io.Print(io, toHex(io, sig))
    ovid/io.Print(io, "\n")
    return 0
  }
  if ovid/mem.Eq(op, "serve") {
    var certFile bytes = ovid/io.Arg(io, 2)
    var keyFile bytes = ovid/io.Arg(io, 3)
    var chacha bool = ovid/mem.Eq(ovid/io.Arg(io, 4), "chacha")
    return serveLoop(io, certFile, keyFile, chacha)
  }
  if ovid/mem.Eq(op, "client") {
    var rootFile bytes = ovid/io.Arg(io, 3)
    var msgHex bytes = ovid/io.Arg(io, 4)
    var pStr bytes = ovid/io.Arg(io, 2)
    var port i64 = 0
    var i i64 = 0
    while i < len(pStr) {
      port = (port * 10) + (pStr[i] - 48)
      i = i + 1
    }
    return runClient(io, port, rootFile, msgHex)
  }
  return 64
}
`

func startOvidTLSServer(t *testing.T, bin, certFile, keyFile, mode string) (string, func()) {
	t.Helper()
	cmd := exec.Command(bin, "serve", certFile, keyFile, mode)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	lineCh := make(chan string, 1)
	go func() {
		var buf [128]byte
		n, _ := stdout.Read(buf[:])
		lineCh <- string(buf[:n])
	}()

	var addr string
	select {
	case line := <-lineCh:
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "LISTENING ") {
			_ = cmd.Process.Kill()
			t.Fatalf("unexpected server line %q (stderr=%s)", line, stderr.String())
		}
		addr = strings.TrimPrefix(line, "LISTENING ")
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("timeout waiting for LISTENING (stderr=%s)", stderr.String())
	}

	stop := func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	t.Cleanup(stop)
	return addr, stop
}

func goEchoRoundTrip(t *testing.T, addr string, rootCert *x509.Certificate, msg []byte) uint16 {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(rootCert)
	conn, err := tls.Dial("tcp", addr, &tls.Config{
		RootCAs:    pool,
		ServerName: "localhost",
		NextProtos: []string{"ovid-echo"},
		MinVersion: tls.VersionTLS13,
		// The Ovid server expects X25519 in the first ClientHello.
		CurvePreferences: []tls.CurveID{tls.X25519},
	})
	if err != nil {
		t.Fatalf("tls.Dial %s failed: %v", addr, err)
	}
	defer conn.Close()
	cs := conn.ConnectionState()
	if cs.Version != tls.VersionTLS13 || cs.NegotiatedProtocol != "ovid-echo" {
		t.Fatalf("unexpected ConnectionState: version=0x%04x alpn=%q", cs.Version, cs.NegotiatedProtocol)
	}

	var frame bytes.Buffer
	binary.Write(&frame, binary.BigEndian, uint32(len(msg)))
	frame.Write(msg)
	if _, err := conn.Write(frame.Bytes()); err != nil {
		t.Fatalf("conn.Write: %v", err)
	}
	reply := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, reply); err != nil {
		t.Fatalf("io.ReadFull: %v", err)
	}
	if !bytes.Equal(reply, msg) {
		t.Fatalf("echo mismatch (len %d vs %d)", len(reply), len(msg))
	}
	return cs.CipherSuite
}

func TestTLS13ServerAndMutualOvid(t *testing.T) {
	dir := mkmod(t, demo(tlsServerEchoHarness))
	bin := filepath.Join(t.TempDir(), "tlssrv")
	var buildOut bytes.Buffer
	if code := Build(dir, bin, &buildOut); code != ExitOK {
		t.Fatalf("build tls server harness exit=%d:\n%s", code, buildOut.String())
	}
	needExec(t)

	t.Run("p256_sign_go_verify", func(t *testing.T) {
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		d32 := priv.D.FillBytes(make([]byte, 32))
		msg := []byte("P-256 signature from Ovid verified by Go crypto/ecdsa")
		out, err := exec.Command(bin, "p256_sign", hex.EncodeToString(d32), hex.EncodeToString(msg)).CombinedOutput()
		if err != nil {
			t.Fatalf("p256_sign failed: %v\n%s", err, out)
		}
		sig, err := hex.DecodeString(strings.TrimSpace(string(out)))
		if err != nil {
			t.Fatalf("bad sig hex %q: %v", out, err)
		}
		digest := sha256.Sum256(msg)
		if !ecdsa.VerifyASN1(&priv.PublicKey, digest[:], sig) {
			t.Fatal("Go ecdsa.VerifyASN1 rejected Ovid P-256 signature")
		}
	})

	now := time.Now()
	makeChainFiles := func(t *testing.T, useP256 bool, sec1EC bool) (rootPEM, chainFile, keyFile string, rootCert *x509.Certificate) {
		t.Helper()
		tmp := t.TempDir()
		var rootPub, leafPub, rootSigner, leafSigner any
		if useP256 {
			rk, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			lk, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			rootPub, leafPub, rootSigner, leafSigner = &rk.PublicKey, &lk.PublicKey, rk, lk
		} else {
			rpub, rpriv, _ := ed25519.GenerateKey(rand.Reader)
			lpub, lpriv, _ := ed25519.GenerateKey(rand.Reader)
			rootPub, leafPub, rootSigner, leafSigner = rpub, lpub, rpriv, lpriv
		}
		rootTmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(1),
			Subject:               pkix.Name{CommonName: "Ovid Server Root"},
			NotBefore:             now.Add(-time.Hour),
			NotAfter:              now.Add(24 * time.Hour),
			KeyUsage:              x509.KeyUsageCertSign,
			BasicConstraintsValid: true,
			IsCA:                  true,
		}
		rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, rootPub, rootSigner)
		if err != nil {
			t.Fatal(err)
		}
		rootCert, _ = x509.ParseCertificate(rootDER)

		leafTmpl := &x509.Certificate{
			SerialNumber: big.NewInt(2),
			Subject:      pkix.Name{CommonName: "localhost"},
			NotBefore:    now.Add(-time.Hour),
			NotAfter:     now.Add(24 * time.Hour),
			DNSNames:     []string{"localhost"},
			IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		}
		leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, rootCert, leafPub, rootSigner)
		if err != nil {
			t.Fatal(err)
		}

		rootPEM = writeCertPEMFile(t, rootDER)
		chainFile = filepath.Join(tmp, "chain.pem")
		var cbuf bytes.Buffer
		pem.Encode(&cbuf, &pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
		pem.Encode(&cbuf, &pem.Block{Type: "CERTIFICATE", Bytes: rootDER})
		os.WriteFile(chainFile, cbuf.Bytes(), 0o644)

		keyFile = filepath.Join(tmp, "key.pem")
		var kbuf bytes.Buffer
		if sec1EC {
			ecDER, err := x509.MarshalECPrivateKey(leafSigner.(*ecdsa.PrivateKey))
			if err != nil {
				t.Fatal(err)
			}
			pem.Encode(&kbuf, &pem.Block{Type: "EC PRIVATE KEY", Bytes: ecDER})
		} else {
			p8, err := x509.MarshalPKCS8PrivateKey(leafSigner)
			if err != nil {
				t.Fatal(err)
			}
			pem.Encode(&kbuf, &pem.Block{Type: "PRIVATE KEY", Bytes: p8})
		}
		os.WriteFile(keyFile, kbuf.Bytes(), 0o600)
		return
	}

	t.Run("ed25519_chacha_and_aes_server", func(t *testing.T) {
		rootPEM, chainFile, keyFile, rootCert := makeChainFiles(t, false, false)

		// 1. Default cipher order (negotiates AES-128-GCM with Go crypto/tls) + negative TLS 1.2 + garbage checks + mutual Ovid.
		addr1, stop1 := startOvidTLSServer(t, bin, chainFile, keyFile, "aes")
		defer stop1()

		cs1 := goEchoRoundTrip(t, addr1, rootCert, []byte("hello pure-Ovid TLS 1.3 server!"))
		if cs1 != tls.TLS_AES_128_GCM_SHA256 {
			t.Fatalf("expected TLS_AES_128_GCM_SHA256, got 0x%04x", cs1)
		}
		// Large (>32KB) multi-record payload.
		big := bytes.Repeat([]byte("ServerMultiRecord12345"), 1800) // ~39.6 KB
		goEchoRoundTrip(t, addr1, rootCert, big)

		// Reject TLS 1.2 client cleanly and ensure server stays alive for subsequent connections.
		pool := x509.NewCertPool()
		pool.AddCert(rootCert)
		if c12, err := tls.Dial("tcp", addr1, &tls.Config{RootCAs: pool, ServerName: "localhost", MaxVersion: tls.VersionTLS12}); err == nil {
			c12.Close()
			t.Fatal("expected TLS 1.2 client to fail against Ovid TLS 1.3 server")
		}
		if rawC, err := net.Dial("tcp", addr1); err == nil {
			rawC.Write([]byte("GET / HTTP/1.1\r\n\r\n"))
			rawC.Close()
		}
		goEchoRoundTrip(t, addr1, rootCert, []byte("still-alive-after-bad-clients"))

		// Pure-Ovid client <-> Pure-Ovid server.
		_, portStr, _ := net.SplitHostPort(addr1)
		out, err := exec.Command(bin, "client", portStr, rootPEM, hex.EncodeToString([]byte("mutual-ovid-tls13"))).CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != "MUTUAL_OK" {
			t.Fatalf("mutual Ovid TLS client<->server failed: %v\n%s", err, out)
		}

		// 2. ChaCha20-Poly1305 preferred server mode.
		addr2, stop2 := startOvidTLSServer(t, bin, chainFile, keyFile, "chacha")
		defer stop2()
		cs2 := goEchoRoundTrip(t, addr2, rootCert, []byte("chacha20-poly1305 server echo"))
		if cs2 != tls.TLS_CHACHA20_POLY1305_SHA256 {
			t.Fatalf("expected TLS_CHACHA20_POLY1305_SHA256, got 0x%04x", cs2)
		}
	})

	t.Run("ecdsa_p256_pkcs8_and_sec1_server", func(t *testing.T) {
		for _, sec1 := range []bool{false, true} {
			name := fmt.Sprintf("sec1_%v", sec1)
			t.Run(name, func(t *testing.T) {
				rootPEM, chainFile, keyFile, rootCert := makeChainFiles(t, true, sec1)
				addr, stop := startOvidTLSServer(t, bin, chainFile, keyFile, "aes")
				defer stop()
				goEchoRoundTrip(t, addr, rootCert, []byte("ecdsa-p256-server-echo"))

				_, portStr, _ := net.SplitHostPort(addr)
				out, err := exec.Command(bin, "client", portStr, rootPEM, hex.EncodeToString([]byte("mutual-p256"))).CombinedOutput()
				if err != nil || strings.TrimSpace(string(out)) != "MUTUAL_OK" {
					t.Fatalf("mutual Ovid P-256 client<->server failed: %v\n%s", err, out)
				}
			})
		}
	})
}
