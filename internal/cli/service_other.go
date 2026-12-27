//go:build !windows

package cli

import "context"

// asService: only Windows talks to its services.
func asService(func(context.Context, func(string, ...any))) (bool, error) { return false, nil }
