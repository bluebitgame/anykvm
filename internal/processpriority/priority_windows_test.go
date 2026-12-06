package processpriority

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestConfigureAboveNormal(t *testing.T) {
	process := windows.CurrentProcess()
	previous, err := windows.GetPriorityClass(process)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := windows.SetPriorityClass(process, previous); err != nil {
			t.Errorf("restore priority: %v", err)
		}
	})
	if err := windows.SetPriorityClass(process, windows.NORMAL_PRIORITY_CLASS); err != nil {
		t.Fatal(err)
	}
	Configure()
	actual, err := windows.GetPriorityClass(process)
	if err != nil {
		t.Fatal(err)
	}
	if actual != windows.ABOVE_NORMAL_PRIORITY_CLASS {
		t.Fatalf("priority = 0x%x, want AboveNormal", actual)
	}
}
