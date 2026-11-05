package videopipe

import (
	"errors"
	"testing"
)

func TestFlightOwnershipAndError(t *testing.T) {
	var f Flight[int]
	defer f.Close()
	entered, release := make(chan struct{}), make(chan struct{})
	failure := errors.New("write failed")
	f.Start(func() (int, error) { close(entered); <-release; return 42, failure })
	<-entered
	select {
	case <-f.Ready():
		t.Fatal("completed before release")
	default:
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("allowed an additional queued send")
			}
		}()
		f.Start(func() (int, error) { return 0, nil })
	}()
	close(release)
	n, err := f.Wait()
	if n != 42 || !errors.Is(err, failure) || f.Ready() != nil {
		t.Fatalf("result %d %v", n, err)
	}
	f.Start(func() (int, error) { return 43, nil })
	if n, err = f.Wait(); n != 43 || err != nil {
		t.Fatalf("reuse %d %v", n, err)
	}
}
