module github.com/kubev2v/go-nfc/plugins/nbdkit-nfc

go 1.25.7

replace github.com/kubev2v/go-nfc => ../..

replace libguestfs.org/nbdkit => ../../../nbdkit/plugins/golang/src/libguestfs.org/nbdkit

require (
	github.com/kubev2v/go-nfc v0.0.0
	libguestfs.org/nbdkit v1.0.0
)

require (
	github.com/vmware/govmomi v0.46.0 // indirect
	golang.org/x/sys v0.47.0 // indirect
)
