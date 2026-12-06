package capture

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const transparencyValueAbsent uint32 = 2
const transparencyPreferencePath = `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`

// Resolve the desktop user's hive, not SYSTEM's HKCU in a service worker.
// Keep the SID for restoration, but open/close hive handles per operation.
func desktopUserHive() func(uint32) (registry.Key, error) {
	var sid string
	return func(access uint32) (registry.Key, error) {
		if sid == "" {
			var session uint32
			if err := windows.ProcessIdToSessionId(uint32(os.Getpid()), &session); err != nil {
				return 0, err
			}
			if session == 0 {
				return 0, fmt.Errorf("transparency requires an interactive desktop session")
			}
			var token windows.Token
			if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
				return 0, err
			}
			user, err := token.GetTokenUser()
			token.Close()
			if err != nil {
				return 0, err
			}
			if user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) || user.User.Sid.IsWellKnown(windows.WinLocalServiceSid) || user.User.Sid.IsWellKnown(windows.WinNetworkServiceSid) {
				if err := windows.WTSQueryUserToken(session, &token); err != nil {
					return 0, fmt.Errorf("desktop user token: %w", err)
				}
				user, err = token.GetTokenUser()
				token.Close()
				if err != nil {
					return 0, err
				}
			}
			if user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
				return 0, fmt.Errorf("desktop user must not be SYSTEM")
			}
			sid = user.User.Sid.String()
		}
		return registry.OpenKey(registry.USERS, sid, access)
	}
}

func newTransparencyEffect(openHive func(uint32) (registry.Key, error), path string, notify func() error) desktopEffect {
	return desktopEffect{name: "transparency", target: 0,
		get: func() (uint32, error) {
			hive, err := openHive(registry.QUERY_VALUE)
			if err != nil {
				return 0, err
			}
			defer hive.Close()
			key, err := registry.OpenKey(hive, path, registry.QUERY_VALUE)
			if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
				return transparencyValueAbsent, nil
			}
			if err != nil {
				return 0, err
			}
			defer key.Close()
			value, kind, err := key.GetIntegerValue("EnableTransparency")
			if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
				return transparencyValueAbsent, nil
			}
			if err != nil {
				return 0, err
			}
			if kind != registry.DWORD || value > 1 {
				return 0, fmt.Errorf("unsupported EnableTransparency type=%d value=%d", kind, value)
			}
			return uint32(value), nil
		},
		set: func(value uint32) error {
			if value > transparencyValueAbsent {
				return fmt.Errorf("invalid transparency state %d", value)
			}
			hive, err := openHive(registry.QUERY_VALUE | registry.SET_VALUE | registry.CREATE_SUB_KEY)
			if err != nil {
				return err
			}
			defer hive.Close()
			var key registry.Key
			if value == transparencyValueAbsent {
				key, err = registry.OpenKey(hive, path, registry.SET_VALUE)
				if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
					return nil
				}
			} else {
				key, _, err = registry.CreateKey(hive, path, registry.SET_VALUE)
			}
			if err != nil {
				return err
			}
			if value == transparencyValueAbsent {
				err = key.DeleteValue("EnableTransparency")
				if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
					err = nil
				}
			} else {
				err = key.SetDWordValue("EnableTransparency", value)
			}
			key.Close()
			if err != nil {
				return err
			}
			return notify()
		},
	}
}

var effectsSendNotifyMessage = windows.NewLazySystemDLL("user32.dll").NewProc("SendNotifyMessageW")

// Refresh preferences asynchronously. A broadcast timeout applies separately to
// each window and can stall capture close for seconds. Async system messages
// cannot carry pointers; WM_SETTINGCHANGE explicitly permits a null area.
func notifyTransparencyChanged() error {
	ok, _, err := effectsSendNotifyMessage.Call(0xffff, 0x001a, 0, 0)
	if ok == 0 {
		return fmt.Errorf("transparency setting notification: %v", err)
	}
	return nil
}
