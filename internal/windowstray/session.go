//go:build windows

package windowstray

// The controller is the only worker. Native window messages carry no Go
// pointers; readiness and completion travel through these bounded channels.
type session struct {
	launch launchState
	ready  chan string
	result chan error
	done   chan struct{}
}

func newSession() *session {
	return &session{
		ready: make(chan string, 1), result: make(chan error, 1), done: make(chan struct{}),
	}
}
func (s *session) start(run func(func(string)) error, wake func()) {
	go func() {
		defer close(s.done)
		err := run(func(url string) { s.ready <- url; wake() })
		s.result <- err
		wake()
	}()
}
