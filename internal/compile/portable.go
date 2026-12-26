package compile

import (
	"embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"ovid/internal/hostfs"
	"ovid/internal/ir"
)

// Target returns the canonical Go platform and default output suffix.
func Target(name string) (string, string, error) {
	switch name {
	case "", "linux", "linux/amd64":
		return "linux/amd64", "", nil
	case "linux/arm64":
		return name, "", nil
	case "windows", "windows/amd64":
		return "windows/amd64", ".exe", nil
	case "windows/arm64":
		return name, ".exe", nil
	case "macos", "darwin", "macos/arm64", "darwin/arm64":
		return "darwin/arm64", "", nil
	case "macos/amd64", "darwin/amd64":
		return "darwin/amd64", "", nil
	case "wasm", "wasip1/wasm":
		return "wasip1/wasm", ".wasm", nil
	}
	return "", "", fmt.Errorf("unknown target %q (choose linux, windows, macos or wasm)", name)
}

//go:embed guest/runtime.go guest/host_*.go
var portableRuntime embed.FS

// PortableBuilder owns a private cache for a sequence of trusted builds.
// The zero value is ready to use. Close ends the session and removes it.
type PortableBuilder struct{ root string }

func (b *PortableBuilder) Close() error {
	if b.root == "" {
		return nil
	}
	err := os.RemoveAll(b.root)
	b.root = ""
	return err
}

// Compile uses the Go toolchain as a cross-assembler and linker.
// Only generated names and quoted data enter the temporary source file.
func (b *PortableBuilder) Compile(p *ir.Program, target string) ([]byte, error) {
	src, err := portableSource(p, target)
	if err != nil {
		return nil, err
	}
	if b.root == "" {
		b.root, err = hostfs.BuildDir()
		if err != nil {
			return nil, err
		}
	}
	dir, err := os.MkdirTemp(b.root, "source-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err = os.CopyFS(dir, portableRuntime); err != nil {
		return nil, err
	}
	if err = os.CopyFS(filepath.Join(dir, "internal", "hostfs"), hostfs.Source); err != nil {
		return nil, err
	}
	if err = os.WriteFile(filepath.Join(dir, "guest", "program.go"), []byte(src), 0600); err != nil {
		return nil, err
	}
	const main = `package main
import "ovid/guest"
func main() { guest.Main() }
`
	if err = os.WriteFile(filepath.Join(dir, "main.go"), []byte(main), 0600); err != nil {
		return nil, err
	}
	// The temporary build runs outside Ovid's module. Give it the same
	// minimum Go version so an older go on PATH cannot silently build it.
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module ovid\n\ngo 1.27.5\n"), 0600); err != nil {
		return nil, err
	}
	goos, arch, _ := strings.Cut(target, "/")
	cmd := exec.Command("go", "-C", dir, "build", "-trimpath", "-ldflags=-s -w", "-o", "program", "main.go")
	// Both compiler intermediates and package archives contain literals.
	// Ignore persisted Go settings and external cache helpers for this build.
	cmd.Env = append(os.Environ(), "GOENV=off", "GOCACHEPROG=", "GOCACHE="+filepath.Join(b.root, "cache"), "GOTMPDIR="+dir, "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+arch, "GOWORK=off", "GO111MODULE=on", "GOFLAGS=")
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("go build for %s: %w: %s", target, err, out)
	}
	return os.ReadFile(filepath.Join(dir, "program"))
}
