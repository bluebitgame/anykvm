package desktop

import (
	"anykvm/internal/windowstray"
	"context"
)

func DefaultTray(string) bool              { return true }
func DefaultConfig(string) (string, error) { return "", nil }

func LoginStatus() (bool, error) { return windowstray.LoginRegistered() }
func SetLogin(enabled bool, o Options) error {
	command := ""
	if enabled {
		var err error
		command, err = windowstray.LoginCommand(o.Executable, o.Arguments())
		if err != nil {
			return err
		}
	}
	return windowstray.SetLogin(enabled, command)
}

func Run(o Options, run func(<-chan struct{})) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	command, _ := windowstray.LoginCommand(o.Executable, o.Arguments())
	return windowstray.Run(ctx, cancel, windowstray.Options{LoginCommand: command, LogPath: o.LogPath}, func(ready func(string)) error {
		ready(o.URL)
		run(ctx.Done())
		return nil
	})
}
