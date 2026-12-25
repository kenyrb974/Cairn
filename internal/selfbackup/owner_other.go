//go:build !unix

package selfbackup

func ownLike(string, string) error { return nil }
