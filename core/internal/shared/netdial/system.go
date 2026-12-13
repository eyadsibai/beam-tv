//go:build !(linux && (!cgo || netgo))

package netdial

// goOnly is whether Go's net resolves names without the C library in this build.
const goOnly = false
