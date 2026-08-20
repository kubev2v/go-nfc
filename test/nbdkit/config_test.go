package nbdkitplugin_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	os.Exit(m.Run())
}

func requireNbdkit(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("nbdkit"); err != nil {
		t.Skip("nbdkit not on PATH")
	}
	return buildPlugin(t)
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func buildPlugin(t *testing.T) string {
	t.Helper()
	root := repoRoot(t)
	plugin := filepath.Join(root, "plugins", "nbdkit-nfc", "nbdkit-nfc-plugin.so")
	build := filepath.Join(root, "plugins", "nbdkit-nfc", "build.sh")
	cmd := exec.Command(build, plugin)
	cmd.Env = append(os.Environ(),
		"PKG_CONFIG_PATH="+filepath.Join(root, "plugins", "nbdkit-nfc", "pkgconfig"),
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Skipf("nbdkit plugin build skipped: %v\n%s", err, out)
	}
	return plugin
}

func TestDumpPlugin(t *testing.T) {
	plugin := requireNbdkit(t)
	out, err := exec.Command("nbdkit", plugin, "--dump-plugin").CombinedOutput()
	if err != nil {
		t.Fatalf("dump-plugin: %v\n%s", err, out)
	}
	s := string(out)
	for _, want := range []string{
		"nfc_has_nfchostport=1",
		"nfc_vddk_compatible_params=1",
		"nfc_has_sessions=1",
		"nfc_has_pipeline=1",
		"nfc_has_multiconn=1",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("dump-plugin missing %q\n%s", want, s)
		}
	}
}

func runNbdkit(t *testing.T, plugin string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nbdkit", append([]string{"-f", plugin}, args...)...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestConfigRequiresServerUserPasswordVM(t *testing.T) {
	plugin := requireNbdkit(t)
	out, err := runNbdkit(t, plugin, "--run", "true")
	if err == nil {
		t.Fatalf("expected missing-server error, got success: %s", out)
	}
	if !strings.Contains(out, "server=") {
		t.Fatalf("want server= required, got:\n%s", out)
	}

	out, err = runNbdkit(t, plugin, "server=127.0.0.1", "--run", "true")
	if err == nil || !strings.Contains(out, "user=") {
		t.Fatalf("want user= required, got err=%v\n%s", err, out)
	}

	out, err = runNbdkit(t, plugin, "server=127.0.0.1", "user=root", "password=x", "--run", "true")
	if err == nil || !strings.Contains(out, "vm=") {
		t.Fatalf("want vm= required, got err=%v\n%s", err, out)
	}
}

func TestConfigRejectsZeroSessionsAndGarbageBool(t *testing.T) {
	plugin := requireNbdkit(t)
	base := []string{"server=127.0.0.1", "user=root", "password=x", "vm=rhel-9-guest"}

	out, err := runNbdkit(t, plugin, append(base, "sessions=0", "--run", "true")...)
	if err == nil || !strings.Contains(out, "sessions") {
		t.Fatalf("sessions=0 must fail, got err=%v\n%s", err, out)
	}

	out, err = runNbdkit(t, plugin, append(base, "insecure=maybe", "--run", "true")...)
	if err == nil || (!strings.Contains(strings.ToLower(out), "boolean") && !strings.Contains(out, "insecure")) {
		t.Fatalf("insecure=maybe must fail, got err=%v\n%s", err, out)
	}
}

func TestConfigIgnoresVddkOnlyParams(t *testing.T) {
	plugin := requireNbdkit(t)
	out, err := runNbdkit(t, plugin,
		"server=127.0.0.1",
		"user=root",
		"password=x",
		"vm=clone-of-clone-of-ameen-RHEL9",
		"libdir=/opt/vmware-vix-disklib-distrib",
		"transports=nbd",
		"--run", "true",
	)
	if strings.Contains(out, "unknown parameter") {
		t.Fatalf("libdir=/transports= are vddk leftovers and must be ignored:\n%s", out)
	}
	if err == nil {
		t.Fatal("connect should still fail (no vSphere), but not on unknown parameter")
	}
}

func TestConfigUnknownParamStillErrors(t *testing.T) {
	plugin := requireNbdkit(t)
	out, err := runNbdkit(t, plugin,
		"server=127.0.0.1", "user=root", "password=x", "vm=n",
		"not-a-real-key=1", "--run", "true")
	if err == nil || !strings.Contains(out, "unknown parameter") {
		t.Fatalf("want unknown parameter, got err=%v\n%s", err, out)
	}
}

func TestConfigPasswordPlusMissingFile(t *testing.T) {
	plugin := requireNbdkit(t)
	out, err := runNbdkit(t, plugin,
		"server=127.0.0.1", "user=root",
		"password=+/no/such/nfc-password",
		"vm=n", "--run", "true")
	if err == nil {
		t.Fatalf("missing password file must fail: %s", out)
	}
}

func TestConfigDashedVMNameIsNotRejectedAsUUID(t *testing.T) {
	plugin := requireNbdkit(t)
	// ConfigComplete should accept a 4-dash name. Failure must be connect, not parse.
	out, err := runNbdkit(t, plugin,
		"server=127.0.0.1", "user=root", "password=x",
		"vm=rhel-9-guest-prod",
		"--run", "true")
	s := out
	if strings.Contains(s, "uuid") && strings.Contains(strings.ToLower(s), "invalid") {
		t.Fatalf("dashed VM name treated as uuid:\n%s", s)
	}
	if err == nil {
		t.Fatal("expected connect failure against 127.0.0.1")
	}
}

func TestConfigPasswordDashAndPipelineZero(t *testing.T) {
	plugin := requireNbdkit(t)
	base := []string{"server=127.0.0.1", "user=root", "vm=rhel-9-guest"}

	out, err := runNbdkit(t, plugin, append(base, "password=-", "--run", "true")...)
	if err == nil || !strings.Contains(strings.ToLower(out), "password") {
		t.Fatalf("password=- must fail at config, got err=%v\n%s", err, out)
	}

	out, err = runNbdkit(t, plugin, append(base, "password=x", "pipeline=0", "--run", "true")...)
	if err == nil || !strings.Contains(out, "pipeline") {
		t.Fatalf("pipeline=0 must fail, got err=%v\n%s", err, out)
	}
}
