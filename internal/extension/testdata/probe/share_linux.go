package main

import "syscall"

var shared [][]byte

// share takes memory that could be shared with another program.
func share(n int) error {
	b, err := syscall.Mmap(-1, 0, n, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED|syscall.MAP_ANON)
	if err != nil {
		return err
	}
	for i := 0; i < len(b); i += 4096 {
		b[i] = 1
	}
	shared = append(shared, b)
	return nil
}
