package service

import (
	"sort"
	"strings"
)

const WorkerStopEnvironment = "ANYKVM_SERVICE_STOP_EVENT"
const workerDesktopEnvironment = "ANYKVM_SERVICE_DESKTOP"
const workerExitDefault = 1001
const workerExitWinlogon = 1002

// Windows environment keys are case-insensitive. Replace rather than append
// duplicate PATH entries, and avoid inheriting another worker's control event.
func serviceWorkerEnvironment(base []string, overrides map[string]string, stopEventName, desktopName string) []string {
	entries := make(map[string]string)
	for _, entry := range base {
		separator := strings.IndexByte(entry, '=')
		if separator == 0 { // Windows drive-current-directory variables, e.g. =C:=C:\.
			if driveSeparator := strings.IndexByte(entry[1:], '='); driveSeparator >= 0 {
				separator = driveSeparator + 1
			}
		}
		if separator > 0 {
			entries[strings.ToUpper(entry[:separator])] = entry
		}
	}
	for key, value := range overrides {
		entries[strings.ToUpper(key)] = key + "=" + value
	}
	entries[WorkerStopEnvironment] = WorkerStopEnvironment + "=" + stopEventName
	entries[workerDesktopEnvironment] = workerDesktopEnvironment + "=" + desktopName
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]string, 0, len(keys))
	for _, key := range keys {
		result = append(result, entries[key])
	}
	return result
}

func serviceDesktopExit(desktop string) uint32 {
	switch {
	case strings.EqualFold(desktop, "Default"):
		return workerExitDefault
	case strings.EqualFold(desktop, "Winlogon"):
		return workerExitWinlogon
	default:
		return 0
	}
}
