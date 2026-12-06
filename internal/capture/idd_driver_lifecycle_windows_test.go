//go:build windows && cgo

package capture

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Always compile the hardware fixture so protocol changes cannot silently make
// the opt-in regression stale. Execution briefly adds a secondary monitor.
func TestIDDDriverSecondaryMonitorLifecycle(t *testing.T) {
	cc, err := exec.Command("go", "env", "CC").Output()
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(t.TempDir(), "idd-secondary-lifecycle.exe")
	if output, err := exec.Command(strings.TrimSpace(string(cc)),
		"testdata/idd_lifecycle_stress_windows.c", "-I../../drivers/windows/AnyKVMDisplay",
		"-O2", "-lsetupapi", "-luser32", "-lgdi32", "-o", program).CombinedOutput(); err != nil {
		t.Fatalf("build secondary monitor lifecycle fixture: %v\n%s", err, output)
	}
	if os.Getenv("ANYKVM_TEST_WINDOWS_IDD_STRESS") != "1" {
		t.Skip("fixture compiled; set ANYKVM_TEST_WINDOWS_IDD_STRESS=1 after deploying the driver, with no virtual target in use")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	output, err := exec.CommandContext(ctx, program).CombinedOutput()
	if err != nil {
		t.Fatalf("installed driver lifecycle: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "Result: PASS; rendered modes=48; explicit removal cycles=12; file cleanup cycles=12") {
		t.Fatalf("incomplete installed driver lifecycle coverage:\n%s", output)
	}
	t.Logf("%s", output)
}

func TestIDDDriverRetiresSwapChainBeforeMonitorDeparture(t *testing.T) {
	compiler, err := exec.LookPath("c++")
	if err != nil {
		t.Skip("C++ compiler unavailable")
	}
	raw, err := os.ReadFile("../../drivers/windows/AnyKVMDisplay/Driver.cpp")
	if err != nil {
		t.Fatal(err)
	}
	source := string(raw)
	section := func(start, end string) string {
		a, b := strings.Index(source, start), strings.Index(source, end)
		if a < 0 || b <= a {
			t.Fatalf("missing production lifecycle section: %s", start)
		}
		return source[a:b]
	}
	header := section("struct MonitorState {", "struct DeviceState {") +
		section("NTSTATUS DeviceState::Remove()", "NTSTATUS DeviceState::Configure(")
	start := strings.Index(source, "NTSTATUS MonitorAssignSwapChain(")
	if start < 0 {
		t.Fatal("missing swap-chain callbacks")
	}
	header += source[start:]
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "idd_driver_lifecycle.hpp"), []byte(header), 0600); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "idd-lifecycle.exe")
	if output, err := exec.Command(compiler, "-std=c++17", "-O2", "-pthread", "-I"+dir, "-I../../drivers/windows/AnyKVMDisplay", "testdata/idd_driver_lifecycle.cpp", "-o", program).CombinedOutput(); err != nil {
		t.Fatalf("build production lifecycle fixture: %v\n%s", err, output)
	}
	if output, err := exec.Command(program).CombinedOutput(); err != nil {
		t.Fatalf("monitor/swap-chain ownership: %v\n%s", err, output)
	}
}
