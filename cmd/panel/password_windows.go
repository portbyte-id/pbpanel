//go:build windows

package main

// readPassword is the Windows stub. The panel only installs on Linux, and
// x/sys/unix offers no way to turn echo off here, so the prompt reports "not a
// terminal" and install generates the password, as a piped install does.
func readPassword() (string, bool) { return "", false }
