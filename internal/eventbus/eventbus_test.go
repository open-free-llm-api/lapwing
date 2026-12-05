package eventbus

import (
	"sync"
	"testing"
	"time"
)

func TestEventBus_SyncSubscribe(t *testing.T) {
	bus := New()
	const testEvent EventKey = "test:sync"

	var order []int
	bus.Subscribe(testEvent, func(payload interface{}) {
		order = append(order, 1)
	})
	bus.Subscribe(testEvent, func(payload interface{}) {
		order = append(order, 2)
	})

	bus.Emit(testEvent, nil)

	if len(order) != 2 || order[0] != 1 || order[1] != 2 {
		t.Fatalf("expected [1, 2], got %v", order)
	}
}

func TestEventBus_AsyncSubscribe(t *testing.T) {
	bus := New()
	const testEvent EventKey = "test:async"

	var wg sync.WaitGroup
	wg.Add(1)

	var received string
	bus.SubscribeAsync(testEvent, func(payload interface{}) {
		defer wg.Done()
		if s, ok := payload.(string); ok {
			received = s
		}
	})

	bus.Emit(testEvent, "hello_async")

	if waitTimeout(&wg, 2*time.Second) {
		t.Fatal("async subscriber timed out")
	}

	if received != "hello_async" {
		t.Fatalf("expected 'hello_async', got %s", received)
	}
}

func TestEventBus_PanicIsolation(t *testing.T) {
	bus := New()
	const testEvent EventKey = "test:panic"

	var executed bool
	bus.Subscribe(testEvent, func(payload interface{}) {
		panic("boom")
	})
	bus.Subscribe(testEvent, func(payload interface{}) {
		executed = true
	})

	bus.Emit(testEvent, nil)

	if !executed {
		t.Fatal("subsequent subscriber should still execute despite panic in previous subscriber")
	}
}

func waitTimeout(wg *sync.WaitGroup, timeout time.Duration) bool {
	c := make(chan struct{})
	go func() {
		defer close(c)
		wg.Wait()
	}()
	select {
	case <-c:
		return false
	case <-time.After(timeout):
		return true
	}
}

