# go-nfc

Go library and CLI for reading vSphere VM disks over NFC (Native File Copy) using the `vddknbdmode7` / NFC block protocol — a VDDK-free alternative to proprietary disk access.

Ported from the [nfc-re](https://gitlab.cee.redhat.com/virt/nfc-re) Python prototype.

## Features

- vSphere login via [govmomi](https://github.com/vmware/govmomi)
- `NfcGetVmFiles` SOAP ticket acquisition (ESXi `ha-nfc-service` or vCenter `nfcService`)
- authd port 902 negotiation (ESXi `nfc`/`nfcssl` and vCenter `vpxa-nfc`/`vpxa-nfcssl`); encrypted disks (`KeyId`) use NBDSSL (needs Cryptographer.Access)
- Snapshot-era VMDK path resolution (`snapshot=`)
- Pipelined NFC block reads (`pipeline=`) and multiple NFC sessions (`sessions=`)
- CLI and nbdkit plugin parameters aligned with **nbdkit-vddk-plugin**
- Integration tests against live vSphere (env-configured)

## Build

```bash
go build -o go-nfc ./cmd/go-nfc
```

## CLI usage

Parameters match nbdkit vddk (`server`, `user`, `password`, `vm`, `port`, `nfchostport`, `thumbprint`, `cookie`, `snapshot`):

```bash
# ESXi direct
go-nfc -server 10.6.46.28 -user root -password '...' \
  -vm mnecas-win2019 --insecure --no-write

# vCenter
go-nfc -server vcenter.example -user administrator@vsphere.local \
  -vm moref=vm-42 --insecure -O disk.raw
```

Short aliases: `-s` (server), `-u` (user), `-p` (password), `-v` (vm name), `-o` (port).

## Library API

```go
client, err := nfc.Connect(ctx, nfc.Config{
    Server: "10.6.46.28", User: "root", Password: "...",
    VMName: "my-vm", Insecure: true,
})
disk, err := client.OpenDisk(ctx, "")
n, err := disk.ReadAt(buf, offset)
```

## nbdkit plugin

See [plugins/nbdkit-nfc/README.md](plugins/nbdkit-nfc/README.md). Build and run:

```bash
cd plugins/nbdkit-nfc && ./build.sh
nbdkit -f -p 10809 ./nbdkit-nfc-plugin.so \
  server=vcenter user=admin@domain password=... vm=my-vm insecure=1
```

## Integration tests

See [test/e2e/README.md](test/e2e/README.md). Use `NFC_SERVER` (ESXi IP or vCenter) with matching credentials — same as nbdkit `server=` / `user=` / `password=`.

```bash
export NFC_SERVER=10.6.46.28
export NFC_USER=root
export NFC_PASSWORD='...'
export NFC_VM_NAME=mnecas-win2019
export NFC_INSECURE=1

go test -tags=integration ./test/e2e/ -v -timeout 30m
```

## License

Apache 2.0 (match govmomi ecosystem).
