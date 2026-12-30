# nbdkit-nfc plugin

Read VM disks over NFC via [nbdkit](https://gitlab.com/nbdkit/nbdkit), using the VDDK-free `go-nfc` library.

Parameters match **nbdkit-vddk-plugin** remote mode, plus NFC throughput knobs:

| Parameter | Required | Description |
|-----------|----------|-------------|
| `server=` | yes | vCenter or ESXi hostname |
| `user=` | yes | Username |
| `password=` | yes | Password, or `+FILENAME` (CDI) |
| `vm=` | yes | VM name, `uuid=...`, or `moref=vm-NN` |
| `file=` | no | VMDK datastore path (default: first disk) |
| `snapshot=` | no | Snapshot name, tree path, or moRef |
| `thumbprint=` | no | SHA1 thumbprint of the server certificate, also checked with `insecure=1` |
| `cookie=` | no | SOAP session cookie reuse |
| `port=` | no | SOAP port (default 443) |
| `nfchostport=` | no | NFC authd port (default 902) |
| `insecure=1` | no | Skip TLS verification when there is no `thumbprint=` |
| `sessions=` | no | Parallel NFC connections (default 1) |
| `pipeline=` | no | In-flight NFC block reads per session (default 16) |
| `multiconn=` | no | Advertise NBD multi-conn (default on when `sessions>1`) |

## Build

The build is self-contained: all Go dependencies — including the nbdkit
golang bindings (`libguestfs.org/nbdkit`) — are vendored in
[`vendor/`](vendor/), and the nbdkit C headers in [`include/`](include/).
Building needs nothing besides Go (with cgo), a C compiler and `pkg-config` —
no nbdkit checkout, no `nbdkit-devel`, no module downloads:

```bash
./build.sh
# → nbdkit-nfc-plugin.so
```

The container flow (`make -C build build`) builds the same thing in a UBI
go-toolset image.

The bindings and headers are vendored from a pinned nbdkit source RPM: the
plugin uses APIs from nbdkit ≥ 1.49 (`nbdkit.ReadPassword`,
`nbdkit.ParseBool`, `nbdkit.Extent`) that no released distribution — nor
the Go module proxy, which only serves release tags — carries yet. When
moving to a newer nbdkit, re-vendor via
`make -C build vendor`
([`build/scripts/vendor-nbdkit.sh`](../../build/scripts/vendor-nbdkit.sh)).

### Re-vendoring after library changes

`vendor/` also carries a snapshot of this repository's packages — the
plugin depends on `github.com/kubev2v/go-nfc` through the `replace ../..`
directive in `go.mod`, and while `vendor/` exists, `go build` compiles
against the snapshot, not the live tree. After any change to `pkg/` or
`internal/`, refresh it and commit `vendor/` together with the change
(the vendored diff mirrors the library diff; the bindings don't churn,
and `include/` and `go.mod`/`go.sum` stay untouched for plain edits):

```bash
make -C build vendor
```

The same command refreshes the requirements when the library's
dependencies moved: it runs `go mod tidy` before `go mod vendor`, which
is a no-op for code-only edits and updates the plugin's
`go.mod`/`go.sum` otherwise.

For tight edit-build cycles, keep a checkout of the pinned nbdkit sources
next to this repository — that is where the `replace` directives point —
and skip the per-run download:

```bash
git clone -b v1.49.3 https://gitlab.com/nbdkit/nbdkit.git ../nbdkit
(cd plugins/nbdkit-nfc && go mod tidy && go mod vendor)  # refresh, no download
GOFLAGS=-mod=mod ./build.sh                              # build against the live pkg/ & internal/
rm -rf ../nbdkit                                         # when done; make -C build vendor
                                                         # refuses to run while it exists
```

Keep that checkout at the pinned version (see
`build/scripts/vendor-nbdkit.sh`): `include/` holds the headers of
exactly that nbdkit, and a drifted checkout would re-vendor bindings
that no longer match them.

## Run

Go plugins must run nbdkit in the foreground (`-f`):

```bash
nbdkit -f -p 10809 ./nbdkit-nfc-plugin.so \
  server=10.6.46.250 \
  user=administrator@vsphere.local \
  password='...' \
  vm=mtv-func-win2019 \
  insecure=1 \
  pipeline=16
```

In another terminal:

```bash
nbdinfo nbd://127.0.0.1:10809
qemu-img convert -p nbd://127.0.0.1:10809 disk.raw
```

## Integration tests

See [test/e2e/README.md](../../test/e2e/README.md). Nbdkit tests use the same `NFC_*` env vars as the library tests.

```bash
export NFC_SERVER=10.6.46.250
export NFC_USER=administrator@vsphere.local
export NFC_PASSWORD='...'
export NFC_VM_NAME=mtv-func-win2019
export NFC_INSECURE=1

go test -tags=integration ./test/e2e/ -run TestNbdkit -v -timeout 30m
```
