// Package proc waits for child processes without reaping them, so that a process-group
// kill can't reach a reused PID.
package proc
