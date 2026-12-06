package processpriority

import (
	"log"
	"os"

	"golang.org/x/sys/windows"
)

// Configure gives every Windows host and desktop worker the same CPU priority.
// Failure is logged without preventing remote access from starting.
func Configure() {
	process := windows.CurrentProcess()
	if err := windows.SetPriorityClass(process, windows.ABOVE_NORMAL_PRIORITY_CLASS); err != nil {
		log.Printf("AnyKVM: process %d CPU priority AboveNormal failed: %v", os.Getpid(), err)
		return
	}
	priority, err := windows.GetPriorityClass(process)
	if err != nil {
		log.Printf("AnyKVM: process %d CPU priority query failed: %v", os.Getpid(), err)
		return
	}
	log.Printf("AnyKVM: process %d CPU priority class=0x%x (AboveNormal=0x%x)", os.Getpid(), priority, windows.ABOVE_NORMAL_PRIORITY_CLASS)
}
