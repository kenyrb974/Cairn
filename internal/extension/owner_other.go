//go:build !unix

package extension

func sameOwner(string) error { return nil }
