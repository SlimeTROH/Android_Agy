//go:build !windows

package main

// os.CreateTemp already creates the file with mode 0600 on POSIX.
func protectPrivateFile(string) error { return nil }
