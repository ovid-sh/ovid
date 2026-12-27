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
