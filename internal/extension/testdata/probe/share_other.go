//go:build !linux

package main

import "errors"

func share(int) error { return errors.New("only on Linux") }
