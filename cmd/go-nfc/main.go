package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/kubev2v/go-nfc/pkg/nfc"
)

func main() {
	var (
		server      = flag.String("server", "", "vSphere server hostname or URL (nbdkit: server=)")
		user        = flag.String("user", "", "Username (nbdkit: user=)")
		password    = flag.String("password", "", "Password (nbdkit: password=)")
		thumbprint  = flag.String("thumbprint", "", "Server SHA1 thumbprint (nbdkit: thumbprint=)")
		cookie      = flag.String("cookie", "", "SOAP session cookie (nbdkit: cookie=)")
		port        = flag.Int("port", 443, "SOAP port (nbdkit: port=)")
		nfcHostPort = flag.Int("nfchostport", 902, "NFC authd port (nbdkit: nfchostport=)")
		vm          = flag.String("vm", "", "VM name, uuid, or moref=vm-NN (nbdkit: vm=)")
		output      = flag.String("O", "disk.raw", "Output raw disk file")
		noWrite     = flag.Bool("no-write", false, "Skip disk write, show metadata only")
		sectors     = flag.Int("sectors", 0, "Max sectors to read (0 = full disk)")
		insecure    = flag.Bool("insecure", false, "Disable TLS certificate verification")
		verbose     = flag.Bool("verbose", false, "Verbose output")
		snapshot    = flag.String("snapshot", "", "Snapshot name, path, or moref (nbdkit: snapshot=)")
		pipeline    = flag.Int("pipeline", 0, "In-flight NFC block reads (0 = default 4)")

		// Short aliases
		s = flag.String("s", "", "Alias for -server")
		u = flag.String("u", "", "Alias for -user")
		p = flag.String("p", "", "Alias for -password")
		v = flag.String("v", "", "Alias for -vm (name only)")
		o = flag.Int("o", 0, "Alias for -port (0 = use -port default)")
	)
	flag.Parse()

	if *s != "" {
		*server = *s
	}
	if *u != "" {
		*user = *u
	}
	if *p != "" {
		*password = *p
	}
	if *v != "" {
		*vm = *v
	}
	if *o != 0 {
		*port = *o
	}

	if *server == "" || *user == "" {
		flag.Usage()
		os.Exit(2)
	}
	vmName, vmUUID, vmMoref := nfc.ParseVM(*vm)
	if vmName == "" && vmUUID == "" && vmMoref == "" {
		fmt.Fprintln(os.Stderr, "vm (-vm or -v) required: name, uuid, or moref=vm-NN")
		os.Exit(2)
	}
	if *password == "" {
		fmt.Fprint(os.Stderr, "Password: ")
		var pass string
		fmt.Fscanln(os.Stdin, &pass)
		*password = pass
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	client, err := nfc.Connect(ctx, nfc.Config{
		Server:            *server,
		User:              *user,
		Password:          *password,
		Thumbprint:        *thumbprint,
		Cookie:            *cookie,
		Port:              *port,
		NfcHostPort:       *nfcHostPort,
		VMName:            vmName,
		VMUUID:            vmUUID,
		VMMoref:           vmMoref,
		Insecure:          *insecure,
		Snapshot:          *snapshot,
		ReadPipelineDepth: *pipeline,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect: %v\n", err)
		os.Exit(1)
	}
	defer client.Close(ctx)

	vs := client.VSphere()
	fmt.Printf("VM Name = %s\n", vs.VM.Name)
	fmt.Printf("VM moRef = %s\n", vs.VMRef.Value)

	ticket := client.Ticket()
	fmt.Printf("NFC port = %d\n", ticket.Port)
	fmt.Printf("NFC host = %s\n", ticket.NfcHost)

	disk, err := client.OpenDisk(ctx, "")
	if err != nil {
		fmt.Fprintf(os.Stderr, "open disk: %v\n", err)
		os.Exit(1)
	}
	defer disk.Close()

	fmt.Printf("disk path: %s\n", disk.Path())
	fmt.Printf("sector size: %d\n", disk.SectorSize())
	fmt.Printf("disk capacity: %d bytes (%.2f GB)\n", disk.Size(), float64(disk.Size())/(1024*1024*1024))

	fmt.Println("\n--- disk metadata ---")
	for k, v := range disk.Metadata() {
		if v == "" {
			v = "(empty)"
		}
		fmt.Printf("  %-24s = %s\n", k, v)
	}

	if *noWrite {
		return
	}

	sectorSize := int64(disk.SectorSize())
	totalSectors := disk.Size() / sectorSize
	if *sectors > 0 && int64(*sectors) < totalSectors {
		totalSectors = int64(*sectors)
	}
	totalBytes := totalSectors * sectorSize

	fmt.Printf("\nwriting to %s\n", *output)
	fmt.Printf("  bytes to read: %d (%.2f GB)\n", totalBytes, float64(totalBytes)/(1024*1024*1024))

	f, err := os.Create(*output)
	if err != nil {
		fmt.Fprintf(os.Stderr, "create output: %v\n", err)
		os.Exit(1)
	}
	defer f.Close()

	if err := f.Truncate(disk.Size()); err != nil {
		fmt.Fprintf(os.Stderr, "truncate: %v\n", err)
		os.Exit(1)
	}

	const readChunk = 16384
	buf := make([]byte, readChunk)
	var written int64
	t0 := time.Now()
	errors := 0

	for off := int64(0); off < totalBytes; {
		n := readChunk
		if int64(n) > totalBytes-off {
			n = int(totalBytes - off)
		}
		nread, err := disk.ReadAt(buf[:n], off)
		if err != nil {
			if errors == 0 {
				fmt.Fprintf(os.Stderr, "\nread error at %d: %v\n", off, err)
			}
			errors++
			_, _ = f.WriteAt(make([]byte, n), off)
			off += int64(n)
			continue
		}
		if _, err := f.WriteAt(buf[:nread], off); err != nil {
			fmt.Fprintf(os.Stderr, "write: %v\n", err)
			os.Exit(1)
		}
		written += int64(nread)
		off += int64(nread)

		if *verbose && written%(16*1024*1024) < readChunk {
			fmt.Fprintf(os.Stderr, "\r%.1f MB written", float64(written)/(1024*1024))
		}
	}

	elapsed := time.Since(t0)
	rate := float64(written) / (1024 * 1024) / elapsed.Seconds()
	fmt.Fprintf(os.Stderr, "\rwrote %.2f GB to %s in %.1fs (%.1f MB/s)\n",
		float64(written)/(1024*1024*1024), *output, elapsed.Seconds(), rate)
	if errors > 0 {
		fmt.Fprintf(os.Stderr, "  %d read errors (zeros written)\n", errors)
	}
}
