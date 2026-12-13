package contract

// runInNamespace: macOS has none, so the checks in seal.go are all there is.
func runInNamespace() (code int, ran bool) { return withoutNamespace() }
