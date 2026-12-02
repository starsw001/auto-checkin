package adapter

import (
	"os"
	"sync"
)

var (
	mu       sync.RWMutex
	registry = map[string]Adapter{}
	order    []string // registration order, so the UI listing is stable
)

// Register adds an adapter to the global registry (keyed by display name).
func Register(a Adapter) {
	mu.Lock()
	defer mu.Unlock()
	if _, exists := registry[a.Name()]; !exists {
		order = append(order, a.Name())
	}
	registry[a.Name()] = a
}

// All returns all registered adapters in registration order.
func All() []Adapter {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Adapter, 0, len(order))
	for _, name := range order {
		if a, ok := registry[name]; ok {
			out = append(out, a)
		}
	}
	return out
}

// allowUnverified lets unverified adapters run (used for smoke-testing).
func allowUnverified() bool { return os.Getenv("ALLOW_UNVERIFIED") == "1" }
