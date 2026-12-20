package kind

// RegisterForTest adds k to the registry and returns a function that removes
// it again. It exists so parse tests can exercise field types with a fake kind
// without the real kind that uses them having to exist yet; production code
// has no use for it, and the registry is not safe for concurrent mutation, so
// tests that use it must not run in parallel.
func RegisterForTest(k Kind) (unregister func()) {
	prev, had := registry[k.Name()]
	registry[k.Name()] = k
	return func() {
		if had {
			registry[k.Name()] = prev
		} else {
			delete(registry, k.Name())
		}
	}
}
