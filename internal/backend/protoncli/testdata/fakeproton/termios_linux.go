//go:build linux

package main

import "golang.org/x/sys/unix"

// echoOff does what golang.org/x/term's ReadPassword does to the terminal on
// standard input before it reads: echo off, line mode and signals on. It returns
// a function that puts the terminal back, which ReadPassword defers, and which
// does not run if the process exits another way.
func echoOff() func() {
	old, err := unix.IoctlGetTermios(0, unix.TCGETS)
	if err != nil {
		return func() {}
	}
	t := *old
	t.Lflag &^= unix.ECHO
	t.Lflag |= unix.ICANON | unix.ISIG
	_ = unix.IoctlSetTermios(0, unix.TCSETS, &t)
	return func() { _ = unix.IoctlSetTermios(0, unix.TCSETS, old) }
}
