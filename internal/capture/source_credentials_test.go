package capture

import (
	"sync"
	"testing"
)

func TestSourceCredentialSnapshots(t *testing.T) {
	var store SourceCredentialsStore
	initial := SourceCredentials{Username: "initial", Password: "initial"}
	if store.SourceCredentials(initial) != initial {
		t.Fatal("zero store lost the original options")
	}
	var workers sync.WaitGroup
	for _, label := range []string{"first", "second"} {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for i := 0; i < 1000; i++ {
				store.UpdateSourceCredentials(SourceCredentials{Username: label, Password: label})
			}
		}()
	}
	for i := 0; i < 2000; i++ {
		snapshot := store.SourceCredentials(initial)
		if snapshot.Username != snapshot.Password {
			t.Fatal("concurrent updates mixed credentials from different snapshots")
		}
	}
	workers.Wait()
	store.UpdateSourceCredentials(SourceCredentials{})
	if store.SourceCredentials(initial) != (SourceCredentials{}) {
		t.Fatal("clearing credentials unexpectedly reused the original secret")
	}
}
