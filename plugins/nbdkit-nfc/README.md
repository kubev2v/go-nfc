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
| `thumbprint=` | no | SHA1 thumbprint |
| `cookie=` | no | SOAP session cookie reuse |
| `port=` | no | SOAP port (default 443) |
| `nfchostport=` | no | NFC authd port (default 902) |
| `insecure=1` | no | Skip TLS verification |
| `sessions=` | no | Parallel NFC connections (default 1) |
| `pipeline=` | no | In-flight NFC block reads per session (default 16) |
| `multiconn=` | no | Advertise NBD multi-conn (default on when `sessions>1`) |

## Build

Requires Go, nbdkit (runtime), and nbdkit headers from a checkout of [nbdkit](https://gitlab.com/nbdkit/nbdkit) (or `nbdkit-devel`).

```bash
./build.sh
# → nbdkit-nfc-plugin.so
```

Set `NBDKIT_SRC` if nbdkit is not at `../../../nbdkit` relative to the repo (edit `pkgconfig/nbdkit.pc` or override `PKG_CONFIG_PATH`).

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
