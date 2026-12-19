package contract

// runInNamespace: macOS has none.
func runInNamespace() (code int, ran bool) { return withoutNamespace() }

func resolverNetwork() error { return noResolverNetwork }
