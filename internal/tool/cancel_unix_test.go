//go:build unix

package tool

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCancelWriter(t *testing.T) {
	if dir := os.Getenv("OVID_TEST_CANCEL_DIR"); dir != "" {
		os.Exit(Fetch(dir, FetchOpts{Pin: true}, os.Stdout))
	}
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			started := make(chan struct{}, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				started <- struct{}{}
				<-r.Context().Done()
			}))
			defer srv.Close()
			src := "module demo\nentry demo\nfetch ext/math " + srv.URL + "/math.ov\n"
			dir := mkmod(t, map[string]string{"ovid.mod": src})
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCancelWriter$")
			cmd.Env = append(os.Environ(), "OVID_TEST_CANCEL_DIR="+dir)
			var out bytes.Buffer
			cmd.Stdout = &out
			cmd.Stderr = &out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case <-started:
			case err := <-done:
				t.Fatalf("not fetching: %v %s", err, out.String())
			}
			marker := filepath.Join(dir, ".ovid-write.lock")
			if _, err := os.Stat(marker); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err == nil || ctx.Err() != nil || last(t, out.String())["error"] != "canceled" {
				t.Fatalf("cancel: %v %s", err, out.String())
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("marker after cancellation: %v", err)
			}
			if got, err := os.ReadFile(filepath.Join(dir, "ovid.mod")); err != nil || string(got) != src {
				t.Fatalf("manifest changed: %s %v", got, err)
			}
		})
	}
}

// A solver that accepts input but never answers must not hold the writer
// hostage. Signal only the CLI so the solver cannot exit by coincidence.
func TestCancelEditVerify(t *testing.T) {
	if dir := os.Getenv("OVID_TEST_VERIFY_DIR"); dir != "" {
		op := EditOp{Op: "replace", ID: "fn:demo.Inc", Text: "func Inc(x i64) i64 {\n  return x + 1\n}\n"}
		os.Exit(runEdit(dir, &EditReq{Ops: []EditOp{op}}, EditOpts{Force: true, Verify: true, Z3Path: filepath.Join(dir, "solver")}, os.Stdout))
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("test solver needs sh")
	}
	const src = "package demo\nimport ovid/io\nfunc Inc(x i64) i64 { return 0 }\nfunc main(io *ovid/io.Cap) i64 { return 0 }\n"
	dir := mkmod(t, demo(src))
	stub := "#!" + sh + "\necho $$ > \"$OVID_TEST_VERIFY_DIR/pid\"\nexec sleep 30\n"
	if err := os.WriteFile(filepath.Join(dir, "solver"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCancelEditVerify$")
	cmd.Env = append(os.Environ(), "OVID_TEST_VERIFY_DIR="+dir, "OVID_NO_CACHE=1")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var pid int
	for pid == 0 {
		select {
		case err := <-done:
			t.Fatalf("solver did not start: %v %s", err, out.String())
		case <-time.After(10 * time.Millisecond):
			data, _ := os.ReadFile(filepath.Join(dir, "pid"))
			pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		}
	}
	marker := filepath.Join(dir, ".ovid-write.lock")
	if _, err := os.Stat(marker); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	err = <-done
	if err == nil || ctx.Err() != nil || last(t, out.String())["error"] != "canceled" {
		t.Fatalf("cancel: %v %s", err, out.String())
	}
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Fatalf("solver %d still running: %v", pid, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("marker after cancellation: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "demo", "main.ov")); err != nil || string(data) != src {
		t.Fatalf("source changed: %s %v", data, err)
	}
}
