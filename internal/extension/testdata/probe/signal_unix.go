//go:build unix

package main

import "syscall"

var probeSignal = syscall.Signal(0) // only asks whether it may
