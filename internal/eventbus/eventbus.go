package eventbus

import (
	"log"
	"sync"
)

type EventKey string

type EventHandler func(payload interface{})

type Subscriber struct {
	Handler EventHandler
	Async   bool
}

// EventBus is a thread-safe in-process pub/sub bus supporting sync and async subscribers.
type EventBus struct {
	mu        sync.RWMutex
	listeners map[EventKey][]Subscriber
}

func New() *EventBus {
	return &EventBus{
		listeners: make(map[EventKey][]Subscriber),
	}
}

// Subscribe registers a handler invoked synchronously in order during Emit.
func (b *EventBus) Subscribe(key EventKey, fn EventHandler) {
	b.subscribe(key, fn, false)
}

// SubscribeAsync registers a handler invoked in its own goroutine during Emit.
func (b *EventBus) SubscribeAsync(key EventKey, fn EventHandler) {
	b.subscribe(key, fn, true)
}

func (b *EventBus) subscribe(key EventKey, fn EventHandler, isAsync bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.listeners == nil {
		b.listeners = make(map[EventKey][]Subscriber)
	}
	b.listeners[key] = append(b.listeners[key], Subscriber{
		Handler: fn,
		Async:   isAsync,
	})
}

// Emit dispatches payload to all subscribers of key with per-handler panic recovery.
func (b *EventBus) Emit(key EventKey, payload interface{}) {
	b.mu.RLock()
	raw := b.listeners[key]
	subscribers := make([]Subscriber, len(raw))
	copy(subscribers, raw)
	b.mu.RUnlock()

	for _, sub := range subscribers {
		if sub.Handler == nil {
			continue
		}
		if sub.Async {
			go func(handler EventHandler) {
				defer func() {
					if r := recover(); r != nil {
						log.Printf("[EventBus] async subscriber panic for event %q: %v", key, r)
					}
				}()
				handler(payload)
			}(sub.Handler)
		} else {
			func() {
				defer func() {
					if r := recover(); r != nil {
						log.Printf("[EventBus] sync subscriber panic for event %q: %v", key, r)
					}
				}()
				sub.Handler(payload)
			}()
		}
	}
}

