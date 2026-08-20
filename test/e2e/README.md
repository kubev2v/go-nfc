# Integration tests

Integration tests against live vSphere. Not run by default (`-tags=integration`).

## Environment variables

Parameter names mirror [nbdkit-vddk-plugin](https://github.com/libguestfs/nbdkit/tree/master/plugins/vddk):

| Variable | nbdkit param | Required | Description |
|----------|--------------|----------|-------------|
| `NFC_SERVER` | `server=` | yes | ESXi or vCenter hostname/URL |
| `NFC_USER` | `user=` | yes | Username |
| `NFC_PASSWORD` | `password=` | yes | Password |
| `NFC_VM_NAME` | `vm=` (name) | one of | Target VM display name |
| `NFC_VM_UUID` | `vm=` (uuid) | one of | VM BIOS UUID |
| `NFC_VM_MOREF` | `vm=moref=` | one of | VM managed object id |
| `NFC_THUMBPRINT` | `thumbprint=` | no | SHA1 thumbprint |
| `NFC_COOKIE` | `cookie=` | no | SOAP session cookie reuse |
| `NFC_PORT` | `port=` | no | SOAP port (default 443) |
| `NFC_NFCHOSTPORT` | `nfchostport=` | no | NFC authd port (default 902) |
| `NFC_INSECURE` | — | no | `1` to skip TLS verification |
| `NFC_READ_BYTES` | — | no | Bytes to read in read tests |
| `NFC_SNAPSHOT` | `snapshot=` | no | Snapshot name, tree path, or moRef (e.g. `snapshot-1022`) |
| `NFC_DISK` | `file=` | no | Comma-separated VMDK paths for extra disk-open tests |

`NFC_URL` is accepted as an alias for `NFC_SERVER`.

Snapshot tests (`TestOpenDiskAtSnapshot`, `TestNbdkitSnapshot*`) use `NFC_SNAPSHOT` when set; otherwise they pick the first root snapshot moRef on the VM.

## Example (ESXi direct)

```bash
export NFC_SERVER=10.6.46.28
export NFC_USER=root
export NFC_PASSWORD='...'
export NFC_VM_NAME=mnecas-win2019
export NFC_INSECURE=1

go test -tags=integration ./test/e2e/ -v -timeout 30m
```

## Example (vCenter)

Same parameters as nbdkit: connect to vCenter with vCenter credentials. NFC ticket acquisition uses `nfcService` (`service=vpxa-nfc`). Authd uses `PROXY vpxa-nfc` with the raw ticket session ID and a plaintext socket (not a second TLS handshake). ESXi direct (`service=nfc`) uses `PROXY nfcssl` + TLS rewrap.

If authd fails with `capability response: EOF` against vCenter tickets, verify the ESXi host NFC proxy config includes `authd.proxy.vpxa-nfc` and `authd.proxy.vpxa-nfcssl`, and that hostd/vpxa are healthy on the ticket host.

```bash
export NFC_SERVER=10.6.46.248
export NFC_USER=administrator@vsphere.local
export NFC_PASSWORD='...'
export NFC_VM_NAME=mnecas-win2019
export NFC_INSECURE=1

go test -tags=integration ./test/e2e/ -v -timeout 30m
```

Copy `.env.example` to `.env` locally (do not commit `.env`).

## nbdkit plugin tests

Requires `nbdkit`, `nbdinfo`, and `nbdsh` on `PATH`. The test harness builds `plugins/nbdkit-nfc/nbdkit-nfc-plugin.so` automatically (needs nbdkit headers — see [plugins/nbdkit-nfc/README.md](../../plugins/nbdkit-nfc/README.md)).

```bash
export NFC_SERVER=10.6.46.250
export NFC_USER=administrator@vsphere.local
export NFC_PASSWORD='...'
export NFC_VM_NAME=mtv-func-win2019
export NFC_INSECURE=1

# Library tests only
go test -tags=integration ./test/e2e/ -run TestConnect -v -timeout 30m

# nbdkit plugin tests only
go test -tags=integration ./test/e2e/ -run TestNbdkit -v -timeout 30m

# Snapshot tests (VM must have at least one snapshot)
go test -tags=integration ./test/e2e/ -run Snapshot -v -timeout 30m

# All integration tests
go test -tags=integration ./test/e2e/ -v -timeout 45m
```
