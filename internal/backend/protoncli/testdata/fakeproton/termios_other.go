//go:build !linux

package main

// echoOff is the Linux terminal handling's stand-in on other systems: nothing.
func echoOff() func() { return func() {} }
