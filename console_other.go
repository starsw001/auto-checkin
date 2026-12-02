//go:build !windows

package main

// setupConsole is a no-op outside Windows (the console subsystem is used).
func setupConsole(attach bool) {}
