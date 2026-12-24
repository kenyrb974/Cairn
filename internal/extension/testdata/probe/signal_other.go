//go:build !unix

package main

import "os"

var probeSignal = os.Kill
