package consultation

import (
	"sync"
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

func TestHubUnregisterDoesNotDropWhenQueueIsFull(t *testing.T) {
	hub := NewHub(nil, nil, nil)
	workers := sync.WaitGroup{}
	t.Cleanup(func() {
		hub.Stop()
		workers.Wait()
	})
	capacity := cap(hub.unregister)
	for range capacity {
		hub.unregister <- nil
	}
	for range capacity + 1 {
		workers.Go(func() { hub.requestUnregister(&Client{}) })
	}
	done := make(chan struct{})
	go func() {
		workers.Wait()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("unregister requests returned while the queue was full")
	case <-time.After(100 * time.Millisecond):
	}
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	received := make(map[*Client]bool)
	for range 2*capacity + 1 {
		select {
		case client := <-hub.unregister:
			if client != nil {
				received[client] = true
			}
		case <-deadline.C:
			t.Fatalf("received %d of %d unregister requests", len(received), capacity+1)
		}
	}
	if len(received) != capacity+1 {
		t.Fatalf("received %d distinct unregister requests, want %d", len(received), capacity+1)
	}
}
