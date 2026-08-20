//go:build integration

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kubev2v/go-nfc/pkg/nfc"
)

// nbdkitServer runs nbdkit -f with the nfc plugin.
type nbdkitServer struct {
	cmd    *exec.Cmd
	port   int
	plugin string
}

func startNbdkit(t *testing.T, cfg Config) *nbdkitServer {
	return startNbdkitWithOptions(t, cfg, false)
}

func startNbdkitSnapshot(t *testing.T, cfg Config) *nbdkitServer {
	return startNbdkitWithOptions(t, cfg, true)
}

func nbdkitPluginArgs(cfg Config, snapshot bool, extra ...string) []string {
	args := []string{
		"server=" + cfg.Server,
		"user=" + cfg.User,
		"password=" + cfg.Password,
		"vm=" + vmParam(cfg),
	}
	if cfg.Insecure {
		args = append(args, "insecure=1")
	}
	if cfg.Port != 0 && cfg.Port != 443 {
		args = append(args, "port="+strconv.Itoa(cfg.Port))
	}
	if cfg.NfcHostPort != 0 && cfg.NfcHostPort != 902 {
		args = append(args, "nfchostport="+strconv.Itoa(cfg.NfcHostPort))
	}
	if cfg.Thumbprint != "" {
		args = append(args, "thumbprint="+cfg.Thumbprint)
	}
	if cfg.Cookie != "" {
		args = append(args, "cookie="+cfg.Cookie)
	}
	if snapshot && cfg.Snapshot != "" {
		args = append(args, "snapshot="+cfg.Snapshot)
	}
	return append(args, extra...)
}

func extraSetsSessions(extra []string) bool {
	for _, a := range extra {
		if strings.HasPrefix(a, "sessions=") {
			return true
		}
	}
	return false
}

func startNbdkitWithOptions(t *testing.T, cfg Config, snapshot bool, extra ...string) *nbdkitServer {
	t.Helper()

	plugin := buildNbdkitPlugin(t)
	port := freePort(t)

	// Default to one NFC session. Four parallel TLS/authd connections have
	// coincided with a host kernel panic in skb_clone (wireguard/nftables).
	if !extraSetsSessions(extra) {
		extra = append([]string{"sessions=1", "multiconn=0"}, extra...)
	}

	args := append([]string{"-f", "-p", strconv.Itoa(port), plugin}, nbdkitPluginArgs(cfg, snapshot, extra...)...)

	cmd := exec.Command("nbdkit", args...)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start nbdkit: %v", err)
	}

	uri := fmt.Sprintf("nbd://127.0.0.1:%d", port)
	if err := waitNBD(t, uri, 90*time.Second); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("nbdkit not ready: %v", err)
	}

	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
		// Let TLS/NFC sockets drain. Rapid connect/teardown over wireguard
		// has coincided with skb_clone kernel panics on this host.
		time.Sleep(2 * time.Second)
	})

	return &nbdkitServer{cmd: cmd, port: port, plugin: plugin}
}

func (s *nbdkitServer) URI() string {
	return fmt.Sprintf("nbd://127.0.0.1:%d", s.port)
}

func buildNbdkitPlugin(t *testing.T) string {
	t.Helper()

	root := repoRoot(t)
	plugin := filepath.Join(root, "plugins", "nbdkit-nfc", "nbdkit-nfc-plugin.so")
	if !pluginSourcesNewer(root, plugin) {
		return plugin
	}

	build := filepath.Join(root, "plugins", "nbdkit-nfc", "build.sh")
	cmd := exec.Command(build, plugin)
	cmd.Env = append(os.Environ(),
		"PKG_CONFIG_PATH="+filepath.Join(root, "plugins", "nbdkit-nfc", "pkgconfig"),
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build nbdkit plugin: %v\n%s", err, out)
	}
	return plugin
}

func pluginSourcesNewer(root, plugin string) bool {
	st, err := os.Stat(plugin)
	if err != nil {
		return true
	}
	newer := false
	dirs := []string{
		filepath.Join(root, "pkg"),
		filepath.Join(root, "internal"),
		filepath.Join(root, "plugins", "nbdkit-nfc"),
		filepath.Join(root, "..", "nbdkit", "plugins", "golang"),
	}
	for _, dir := range dirs {
		_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") {
				return nil
			}
			if info.ModTime().After(st.ModTime()) {
				newer = true
			}
			return nil
		})
	}
	return newer
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	// test/e2e/nbdkit_helpers.go -> repo root
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

func waitNBD(t *testing.T, uri string, timeout time.Duration) error {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		cmd := exec.Command("nbdinfo", uri)
		if err := cmd.Run(); err == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("timeout waiting for %s", uri)
}

func nbdExportSize(t *testing.T, uri string) int64 {
	t.Helper()
	out, err := exec.Command("nbdinfo", "--json", uri).Output()
	if err != nil {
		t.Fatalf("nbdinfo --json: %v", err)
	}
	var doc struct {
		Exports []struct {
			ExportSize int64 `json:"export-size"`
		} `json:"exports"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("parse nbdinfo json: %v", err)
	}
	if len(doc.Exports) == 0 {
		t.Fatal("nbdinfo: no exports")
	}
	return doc.Exports[0].ExportSize
}

func nbdMapCovered(t *testing.T, uri string) uint64 {
	t.Helper()
	out, err := exec.Command("nbdinfo", "--map", uri).Output()
	if err != nil {
		t.Fatalf("nbdinfo --map: %v\n%s", err, out)
	}
	var covered uint64
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		off, err1 := strconv.ParseUint(fields[0], 10, 64)
		length, err2 := strconv.ParseUint(fields[1], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		end := off + length
		if end > covered {
			covered = end
		}
	}
	if covered == 0 {
		t.Fatalf("nbdinfo --map parsed no extents:\n%s", out)
	}
	return covered
}

func nbdPread(t *testing.T, uri string, off, n int64) []byte {
	t.Helper()
	script := fmt.Sprintf(
		"import sys; sys.stdout.buffer.write(h.pread(%d, %d))",
		n, off,
	)
	out, err := exec.Command("nbdsh", "-u", uri, "-c", script).Output()
	if err != nil {
		t.Fatalf("nbdsh pread: %v", err)
	}
	if int64(len(out)) != n {
		t.Fatalf("nbdsh read %d bytes, want %d", len(out), n)
	}
	return out
}

func vmParam(cfg Config) string {
	if cfg.VMMoref != "" {
		return "moref=" + cfg.VMMoref
	}
	if cfg.VMUUID != "" {
		return "uuid=" + cfg.VMUUID
	}
	return cfg.VMName
}

func libraryDiskSize(t *testing.T, cfg Config) int64 {
	return libraryDiskSizeAt(t, cfg, false)
}

func librarySnapshotDiskSize(t *testing.T, cfg Config) int64 {
	return libraryDiskSizeAt(t, cfg, true)
}

func libraryDiskSizeAt(t *testing.T, cfg Config, snapshot bool) int64 {
	t.Helper()
	ctx := context.Background()
	if snapshot {
		cfg.Snapshot = requireSnapshot(t, cfg)
	}
	client, err := nfc.Connect(ctx, cfg.NFCConfig())
	if err != nil {
		t.Fatalf("library connect: %v", err)
	}
	defer client.Close(ctx)
	disk, err := client.OpenDisk(ctx, "")
	if err != nil {
		t.Fatalf("library open disk: %v", err)
	}
	defer disk.Close()
	return disk.Size()
}

func librarySnapshotPread(t *testing.T, cfg Config, off int64, n int) []byte {
	t.Helper()
	ctx := context.Background()
	cfg.Snapshot = requireSnapshot(t, cfg)
	client, err := nfc.Connect(ctx, cfg.NFCConfig())
	if err != nil {
		t.Fatalf("library connect: %v", err)
	}
	defer client.Close(ctx)
	disk, err := client.OpenDisk(ctx, "")
	if err != nil {
		t.Fatalf("library open disk: %v", err)
	}
	defer disk.Close()
	buf := make([]byte, n)
	read, err := disk.ReadAt(buf, off)
	if err != nil {
		t.Fatalf("library read: %v", err)
	}
	if read != n {
		t.Fatalf("library read %d bytes, want %d", read, n)
	}
	return buf
}

func requireSnapshot(t *testing.T, cfg Config) string {
	t.Helper()
	if cfg.Snapshot != "" {
		return cfg.Snapshot
	}
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect for snapshot lookup: %v", err)
	}
	defer client.Close(ctx)
	name, err := client.VSphere().FirstSnapshotName(ctx)
	if err != nil {
		t.Fatalf("snapshot required: %v", err)
	}
	return name
}

func libraryDiskPath(t *testing.T, cfg Config) string {
	t.Helper()
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("library connect: %v", err)
	}
	defer client.Close(ctx)
	path, err := client.VSphere().FirstDiskPath()
	if err != nil {
		t.Fatalf("disk path: %v", err)
	}
	return path
}

func libraryPread(t *testing.T, cfg Config, off int64, n int) []byte {
	t.Helper()
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("library connect: %v", err)
	}
	defer client.Close(ctx)
	disk, err := client.OpenDisk(ctx, "")
	if err != nil {
		t.Fatalf("library open disk: %v", err)
	}
	defer disk.Close()
	buf := make([]byte, n)
	read, err := disk.ReadAt(buf, off)
	if err != nil {
		t.Fatalf("library read: %v", err)
	}
	if read != n {
		t.Fatalf("library read %d bytes, want %d", read, n)
	}
	return buf
}

func runNbdkitExpectFail(t *testing.T, cfg Config, extra ...string) string {
	t.Helper()
	plugin := buildNbdkitPlugin(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	args := append([]string{"-f", plugin}, nbdkitPluginArgs(cfg, false, extra...)...)
	args = append(args, "--run", "true")
	cmd := exec.CommandContext(ctx, "nbdkit", args...)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected nbdkit failure, got success:\n%s", out)
	}
	return string(out)
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func hasNonZeroBytes(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return true
		}
	}
	return false
}
