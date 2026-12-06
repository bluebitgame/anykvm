//go:build windows && cgo

package native

import (
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestIdleHostPollDoesNotBusyWait(t *testing.T) {
	host, err := NewHost("127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	cpuTime := func() time.Duration {
		var created, exited, kernel, user windows.Filetime
		if err := windows.GetProcessTimes(windows.CurrentProcess(), &created, &exited, &kernel, &user); err != nil {
			t.Fatal(err)
		}
		kernelTicks := uint64(kernel.HighDateTime)<<32 | uint64(kernel.LowDateTime)
		userTicks := uint64(user.HighDateTime)<<32 | uint64(user.LowDateTime)
		return time.Duration(kernelTicks+userTicks) * 100
	}
	for _, test := range []struct {
		name       string
		ms, rounds int
	}{
		{"short_wait", 5, 120},
		{"control_wait", 150, 4},
	} {
		t.Run(test.name, func(t *testing.T) {
			started, cpuStarted := time.Now(), cpuTime()
			for range test.rounds {
				event, err := host.Poll(test.ms)
				if err != nil || event.Type != 0 {
					t.Fatalf("idle poll: event=%+v err=%v", event, err)
				}
			}
			elapsed, cpu := time.Since(started), cpuTime()-cpuStarted
			t.Logf("idle Poll(%d): wall=%s process_cpu=%s", test.ms, elapsed, cpu)
			if elapsed < 400*time.Millisecond {
				t.Fatalf("idle polling did not honor its wait budget: %s", elapsed)
			}
			if cpu > elapsed/3 {
				t.Fatalf("idle ENet polling consumed excessive CPU: %s over %s", cpu, elapsed)
			}
		})
	}
}
