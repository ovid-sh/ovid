# Ovid

Ovid is a small compiled language whose toolchain is built for agents. A
program is plain `.ov` text; every tool command answers in JSON lines
(the read commands as text, with `--json` for the records); every
error carries a file, line, column, the offending source line, and when
known what was expected, what was found, and a hint. Edits can be made by
hand or through id-addressed batch edits that are checked before they are
written.

The default output is a static Linux x86-64 ELF binary with no libc.
The Go toolchain can also target Windows, macOS, Linux ARM64 and WASI. Ovid is
written twice: in Go (`cmd/ovid`, the toolchain agents use today) and in
Ovid itself (`prog/`, the self-hosted compiler).

## Quick start

Install the latest stable Go release (minimum 1.27.5) to build the CLI.

```sh
go build -o bin/ovid ./cmd/ovid
bin/ovid init hello && cd hello
ovid run            # hello, world
ovid test           # runs TestGreeting
ovid help           # overview; `ovid help agent` is everything before a first edit
```

## Cross-compilation

From a module directory, use the Go version of `ovid` to build an Ovid program.

```sh
ovid build --target linux   -o bin/hello-linux
ovid build --target windows -o bin/hello.exe
ovid build --target macos   -o bin/hello-mac
ovid build --target wasm    -o bin/hello.wasm
wasmtime bin/hello.wasm
```

| Target | Default platform | Other supported platform |
|---|---|---|
| `linux` | `linux/amd64` | `linux/arm64` |
| `windows` | `windows/amd64` | `windows/arm64` |
| `macos` or `darwin` | `darwin/arm64` | `darwin/amd64` (Intel) |
| `wasm` | `wasip1/wasm` (WASI Preview 1 command) | |

You can pass any platform in the table directly to `--target`. Without `-o`,
the output is `bin/<module name>` with `.exe` on Windows targets and `.wasm`
on WASI. Use distinct output paths to keep Linux and macOS builds together.

Each CLI invocation keeps generated source, Go intermediates and the build
cache in a private directory removed when the build ends.

All targets except `linux/amd64` need Go 1.27.5+ on the build host's PATH.
Ovid translates the checked, lowered program to temporary Go source and
links the Go runtime into the executable. These builds support arguments,
stdio, heap allocation (up to 1 GiB of guest address space), basic files,
directory reads, clocks and randomness. WASI file access needs preopened
directories. WASI guests use a 24 MiB pool for the initial image and
written pages. Untouched pages in later mappings take no pool space.
Exhausting the pool exits with code 71. The WebAssembly host must also
have space to instantiate the module and run Go. WASI Preview 1 cannot enforce Unix permission bits, so the
runtime rejects chmod, file creation modes other than 0666 and directory
creation modes other than 0777. This includes private temporary files.
On Windows, 0755 directories grant other users read and traverse access,
and 0700 directories restrict access to the creating user. Both block
inherited write grants. Windows supports 0666 file creation and exclusive write-only 0600
creation on volumes with persistent ACLs. Private temporary files grant
access only to the creating user. Atomic writes keep this restriction
even for 0644 and 0755 output. Other chmod requests return ENOSYS.

Portable `Fstat` and `FstatAt` use the Linux x86-64 layout. Windows and
WASI report host file identity, link count and timestamps, with -1 for
unavailable Unix owner, group, device-type and block fields. Windows
streams without file metadata also use -1 for identity and times.
Unsupported system calls, including sockets, process creation,
file mapping and locking, return ENOSYS (38). Runtime traps use Go panics.
The syscall receipt, `--verify-elide`, `ovid run`, `ovid test` and the
self-hosted compiler's output remain specific to Linux x86-64.

To cross-compile the **Ovid CLI itself**, run `./scripts/build-tools.sh` from
the repository root. It writes the four default builds under
`bin/<os>-<arch>/`. A WASI-hosted CLI can check modules and emit Linux
x86-64 binaries to new paths in a writable preopened directory with hard link
support. It publishes the completed public file with a link and refuses
to overwrite existing files, initialize or edit modules, pin packages,
or write dumps to files. Use `ovid dump` on stdout. Commands that launch
external tools or programs require a host with process support.

## A module

```text
ovid.mod              module <name> / entry <pkg>
<pkg path>/*.ov       one directory per package; any number of files
```

The entry package has `func main(io *ovid/io.Cap) i64`, or, for an HTTP
handler, `func handle(io *ovid/io.Cap, req *ovid/http.Request, res
*ovid/http.Response) i64` and no main: `ovid build` then writes the main
itself, a host that reads requests from stdin one after another
(Content-Length framed), writes each response to stdout, and resets the heap
between them.

The package path is the directory path. `ovid/io`, `ovid/mem`, `ovid/test` (`Eq`, `True`: a failing check prints got/want), `ovid/crypto` (SHA-256, SHA-512, HMAC-SHA256, HKDF-SHA256, ChaCha20-Poly1305, AES-128-GCM, X25519, Ed25519, ECDSA P-256, RSA verify, X.509 PEM/DER chain verification), `ovid/tls` (RFC 8446 TLS 1.3 client and server), and `ovid/http` (an HTTP handler's request and response, stdio/TCP/TLS hosts, and an HTTP/1.1 + HTTPS client) ship with
the toolchain (`std/`, embedded in the binary). A module cannot replace them:
a package of its own with one of those paths is an error (`reserved_path`),
and `ovid.mod` has no way to name another standard library. Only the shipped
`ovid/io` may call `syscall`, so what a checked program can ask of the kernel
is what `std/ovid/io` asks. `ovid build` lists the system calls the program
it wrote for Linux x86-64 can reach (`"syscalls":[1,9,60]` for hello), which is enough to run
it under a seccomp filter that allows nothing else.

## Commands

Every command prints JSON lines and the last line has `"ok"`, except
`help`, `run`, `dump` without `-o` (one JSON document), and the read
commands (`outline`, `show`, `refs`, `grep`), which print text by default:
`outline`, `refs`, and `grep` still end with the JSON `"ok"` line, a
successful `show` prints a header and the source with no JSON line, and
`--json` makes any of the four print records. Exit codes:
0 ok, 1 errors, 2 stale edit, 64 usage, 124 `run --timeout` ended the program, 125 `run` could not build or start it.

| command | what |
|---|---|
| `ovid init <dir>` | new module with a main and a test |
| `ovid check [--facts]` | errors, then a summary with the module revision |
| `ovid build [--target platform] [-o out] [--verify-elide]` / `ovid run [-- args]` | compile, leaving out `_test.ov` files (`--verify-elide` uses Z3 to elide proved redundant overflow and bounds checks); run passes stdio and the exit code through and reports a death by signal on stderr, on Linux with the statement and call stack |
| `ovid run --json [--timeout 5s] [--max-output N]` | run with the output captured: one last line with `exit` or `signal`, `stdout`, `stderr`, and `truncated` |
| `ovid test [--run substr] [--list]` | each `TestX(io *ovid/io.Cap) i64` in its own process; 0 passes; a failure names the `return` that produced it, a crash its signal (on Linux, the statement and call stack) |
| `ovid verify [--pkg P] [--func F] [--std]` | deductive formal verification (VCGen + Z3) of signed `i64` overflow, div-by-zero, bounds, and `// @requires`/`@ensures`/`@invariant`/`@assert` specs (`TestStdParsersVerified` guards 50 std DNS, HTTP, X.509, and TLS parsers at `proved`) |
| `ovid fetch [--pin] [--verify] [--offline]` | resolve `fetch` packages in `ovid.mod` into `.ovid/cache/<sha256>.ov`, optionally pinning hashes (`--pin`), requiring pins (`--verify`), or running offline (`--offline`) |
| `ovid outline [--pkg P] [--ids]` | packages, or a package's decls one line each: line and signature (a struct by its field count), with id and hash after `--ids` |
| `ovid show <id\|name>... [--ids] [--exprs]` | source of a node (a decl with its doc comment) under a header with its id and hash; `--ids` tags each statement line with its id; a statement's expressions are listed with ids and hashes |
| `ovid refs <id\|name>` | every use the checker resolves to a func, type, field, const, param, or local, grouped by the decl it is in (`--name` picks one of the two locals a two-result `var` declares) |
| `ovid grep <regexp>` | matching lines grouped by file and enclosing decl |
| `--json` | on `outline`, `show`, `refs`, `grep`: one JSON record per line instead of text |
| `--offset N`, `--limit N` | `outline`, `refs`, and `grep` print 200 records a page; the last line has `total`, `has_more`, and `next_offset` |
| `ovid edit <file\|-> [--show]` | batch of replace/delete/insert/append ops, planned and checked as one (a refused batch leaves source unchanged); returns new ids and hashes |
| `ovid replace <id>`, `insert --after <id>`, `append <id>`, `delete <id>` | one edit op with its code on stdin, so a heredoc needs no JSON escaping |
| `ovid rename <id\|name> <new>` | rewrites the declaration and the uses the checker resolved to it, never a field or local spelled the same; refuses collisions and new errors |
| `ovid move <id\|name>... <pkg>` | move decls to another (or a new) package, planned and checked as one (a refused move leaves source unchanged); requalifies uses, adds imports |
| `ovid dump [--pkg P] [-o file]` | the program tree as one JSON document (large, for tools); `--pkg` keeps one package, `-o` writes it to a file |

All commands take `-C <dir>`; by default they use the module that contains
the working directory. `ovid help commands`, `ovid help edit`, and
`ovid help ids` document the output formats; [docs/PROTOCOL.md](docs/PROTOCOL.md)
is the contract they share: exit codes, error codes, and receipts.

An edit names nodes by id (`fn:pkg.Name`, `st:pkg.Func:3`, ...; see
`ovid help ids`) or by name (`Sum`, `util.Sum`, `Pair.next`), and carries
a guard: the hash that `outline`/`show` printed (`--expect`), the module
revision (`--rev`), or an explicit `--force`; only appending new decls to a
package goes without. If that node's text has changed since it was read,
the edit is refused with exit 2 and the current text.
Statement and expression ids are positions that an insert renumbers, so an
edit to one must carry a hash, and that hash covers the whole decl around
it: after any change to that decl the edit is refused, so it cannot land on
a statement that took the id, while edits to other decls are unaffected. After applying, the module is reparsed and
checked in memory. An edit that adds check errors is refused unless
`--allow-broken` is given; `--require-clean` also refuses one that leaves
any, `--verify` also runs Z3 verification on touched functions and their
direct callers before writing. `--dry-run` leaves source files unchanged.
Loading dependencies may populate `.ovid/cache`, and `--verify` may
update the verification cache even during a dry run.

Agents can share a module when all writers use updated clients, even on
Unix alone. Writers create `.ovid-write.lock` exclusively in the module
root so the lock survives replacement of `ovid.mod` by `fetch --pin`.
A writer waits for the lock at most 10 s (`OVID_LOCK_TIMEOUT`),
saying so, then fails with `lock_timeout`. The lock does not make a stale read safe: when two agents read the
same code and both change it, only the hash catches the second one (exit 2,
re-read).

## Language, briefly

`i64`, `bool`, `bytes`, and pointers to structs (`*T`). Struct fields are 8 bytes (a `bytes` field 16) and `sizeof(T)` gives a struct's size.
A `bytes` is an address and a length: `"lit"` is one in read-only memory, `bytes(p, n)` one over memory of your own, `b[i]` the byte (and `b[i] = v` stores one), `b[i:j]` the subrange without a copy, `len(b)` the length; every index and bound is checked, and a failed check traps.
Read-only constant tables (`const T [N]i64 = {...}`, read as `T[i]` with a bounds check, `len(T)`).
No struct values, globals, function pointers, methods, generics, or implicit
allocation. Parameters take at most six words (a `bytes` is two); one result, or a value and an error code (`func F() (i64, i64)`, received as `var v i64, e i64 = F()`; a call that is not received is a check error). Operators follow Go
precedence and are signed: `+`, `-`, `*`, and unary `-` trap on signed `i64` overflow (`SIGILL`), while `wadd`, `wsub`, and `wmul` provide two's-complement wrapping; `>>` is arithmetic, and `ushr`, `umulhi`, `udiv`, `urem`, and `ult` are the unsigned forms. `strptr("…")`
and `strlen("…")` are a literal's address and length as two `i64`, and `ptr(b)` a bytes' address, for a syscall path. Memory is `load8/16/32/64`, `store8/16/32/64`, `bswap16/32/64`, and
`ovid/io.Alloc`. `main` is `func main(io *ovid/io.Cap) i64`; `io` is the
capability for argv, the heap, syscalls, and files, and `syscall` is only allowed in
`ovid/io`. Every `ovid/io` func that opens, names, or creates a file, or gets a
stream, takes `io`, and one that uses an open file takes its handle:
`ovid/io.Open(io, path, flags, mode)` returns a `*ovid/io.File` for `Read`,
`Write`, and `Close`, `ovid/io.Stdout(io)` and its kin are the standard streams,
and `ovid/io.Print(io, b)` writes to stdout. Other packages' funcs and consts spell the import path:
`ovid/mem.Copy(dst, src)`, `ovid/io.O_RDONLY`; a one-segment import may be
written `util.F()`. Imports may not form a cycle (`import_cycle`), so the
packages are a DAG.

## Self-hosting

`prog/` is the compiler again, written in Ovid (across seven
packages: AST/module parser, typechecker, lowering, x86-64 assembler, ELF writer, code generator, and CLI). It reads `ovid.mod` and `.ov` files itself and offers
`check`, `build`, `dump`, `refs`, `test`, `rename`, and `fetch`; give it the standard library with
`--std <dir>`, since only the Go binary embeds it. Its `refs` prints what
the Go toolchain's does, from the uses its checker records; the other
agent commands (`show`, `grep`, `edit`, `move`, `verify`) exist
only in the Go toolchain.

```sh
bin/ovid build -C prog -o /tmp/s1          # Go compiles the Ovid compiler
/tmp/s1 build prog -o /tmp/s2 --std std    # which compiles itself
cmp /tmp/s1 /tmp/s2                        # byte-identical
```

The two compilers emit byte-identical binaries for the same source, and
`go test ./internal/tool -run TestSelfHost` checks it. The self-hosted
compiler is about 345 KB (344,487 bytes measured, including self-hosted `ovid fetch` and pure-Ovid TLS 1.3 with AES-128-GCM, ChaCha20-Poly1305, X25519, Ed25519, ECDSA P-256, RSA, and X.509 for `https://` `ovid.mod` `fetch` on top of the 234 KB HTTP/DNS baseline), and `TestSelfHostSize` fails if it outgrows its
budget. On starship (Ryzen 7 8745HS, 2026-10-04) it built `prog/` in 9 ms,
against 27 ms for the Go one, and a generated program of 100,000 funcs
(300,000 lines) in 0.57 s against 2.25 s. One command measures all of it:

```sh
go test ./internal/tool -run '^$' -bench .
```

## Tests

```sh
go test ./...
```

`tests/` is a corpus of Ovid programs with their expected exit code, output,
or diagnostics written as comments; add a test by adding a file. See
[tests/README.md](tests/README.md).

`tests/agent/` is an exercise for agents: tasks with goals a program
checks, from writing a small program to recovering from a stale edit. `go
test` checks that the reference solutions meet them;
`go run ./tests/agent/run` gives the tasks to a model and records how it
did. Re-run it when a command's output or defaults change, and record the
results in `docs/AGENT_FEEDBACK.md`. See
[tests/agent/README.md](tests/agent/README.md).

## Nix

```sh
nix run github:ovid-sh/ovid -- check   # the toolchain, nothing installed
nix develop                            # go, gopls, jq, z3, and ovid
nix flake check                        # go test; on x86_64-linux also prog/, self-hosting, a NixOS VM
```

Ovid's output is static and has no libc, so it runs on NixOS as built: no
patchelf, no nix-ld. `lib.buildOvidProgram pkgs { pname; src; }` builds a
module into `$out/bin` and keeps the build receipt (size, system calls) in
`$out/share/ovid`; `packages.hello-image` is a container holding that
binary and nothing else. A flake sees only files git tracks: `git add` a
new `.ov` file before `nix build` can find it.

On NixOS, `nixosModules.default` runs such a program as a service, and the
receipt becomes its seccomp filter:

```nix
services.ovid.programs.cat = { package = catfile; args = [ "/etc/os-release" ]; };
```

`ovid-cat.service` runs sandboxed (`DynamicUser`, `ProtectSystem=strict`,
...) with `SystemCallFilter` set to the receipt's system calls by name,
plus the few systemd always allows; any other call kills it with SIGSYS.
`lib.syscallFilter` makes that filter for a unit of your own.

An HTTP handler serves the network with no code of its own for it:

```nix
services.ovid.programs.greet = { package = greet; listen = 8080; };
```

systemd listens on `ovid-greet.socket` and starts `ovid-greet@.service`
for each connection, with the connection as standard input and output,
which the host `ovid build` writes for a handler already reads and writes.
That process serves the connection's requests in turn and never gets a
system call to open a socket of its own. The host waits for a request
with no timeout, so each connection lives at most `RuntimeMaxSec` (60 s by
default), and on a port one IP address holds at most 8 of the socket's 64
connections. Behind a proxy every client is the proxy's address: raise
`MaxConnectionsPerSource` there (a unix socket path has no such limit).

## HTTPS package servers

The Ovid TLS server requires an X25519 key share in the first ClientHello.
With Go 1.27.5, clients using the default TLS configuration may omit that
share. The Go CLI offers X25519 alongside a hybrid share by default and
honors the `tlsmlkem=0` and `tlssecpmlkem=0` settings in `GODEBUG`. With
`tlsmlkem=0`, fetches first offer X25519 and P-256 so Go sends X25519 first.
If TLS negotiation fails before the HTTP request, the CLI can retry once
with P-384 and P-521 also enabled. Certificate validation failures are
final. Both attempts share the same timeout. HTTPS proxies use the same
X25519-first negotiation independently of the package server, including
when the package URL uses plain HTTP.

By default, fetches verify certificates against system roots, respect proxy
settings and reuse connections. For a private package server, set
`OVID_CA_FILE` to its CA bundle in PEM format. These fetches connect directly
and use a separate transport for each request.

## Not yet

`ovid/tls` and `ovid/http` provide a pure-Ovid RFC 8446 TLS 1.3 client and server (`TLS_AES_128_GCM_SHA256` and `TLS_CHACHA20_POLY1305_SHA256`, `X25519`, Ed25519, ECDSA P-256, RSA-PSS-SHA256), `examples/pkgserver` serves both `http://` and `https://`, and both the Go toolchain and self-hosted compiler resolve `https://` `ovid.mod` `fetch` packages. TLS session resumption/0-RTT and HTTP/2 remain future work. See `COMMITMENTS.md`.
