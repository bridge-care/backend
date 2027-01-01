package consultation

import (
	"testing"
	"time"
)

func TestHubStopWaitsForRunAndCanRepeat(t *testing.T) {
	hub := NewHub(nil, nil, nil)
	hub.mu.Lock()
	go hub.Run()
	done := make(chan struct{})
	go func() {
		hub.Stop()
		close(done)
	}()
	select {
	case <-done:
		hub.mu.Unlock()
		t.Fatal("Stop returned before hub cleanup could finish")
	case <-time.After(25 * time.Millisecond):
		hub.mu.Unlock()
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Stop did not finish")
	}
	repeated := make(chan struct{})
	go func() {
		hub.Stop()
		close(repeated)
	}()
	select {
	case <-repeated:
	case <-time.After(time.Second):
		t.Fatal("repeated Stop did not finish")
	}
}
