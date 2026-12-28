package transfer

import (
	"context"
	"path"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// clearBatch is how many paths are deleted by one request.
const clearBatch = 200

// Stale is what the target has and the source has not: an old world next to
// the new one, for a game that reads every file of a folder. skip stays, as
// for the copy. A folder that holds nothing else is given whole. These files
// leave have; files is how many they are.
func Stale(want, have Contents, skip Skip) (paths []string, files int) {
	keep := map[string]bool{} // folders with something that stays
	hold := func(name string) {
		for at := path.Dir(name); at != "." && at != "/" && !keep[at]; at = path.Dir(at) {
			keep[at] = true
		}
	}
	for name := range want {
		hold(name)
	}
	var old []string
	for name := range have {
		if _, ok := want[name]; ok || skip.Has(name) {
			hold(name)
			continue
		}
		old = append(old, name)
	}
	seen := map[string]bool{}
	for _, name := range old {
		delete(have, name)
		at := name
		for up := path.Dir(at); up != "." && up != "/" && !keep[up]; up = path.Dir(up) {
			at = up
		}
		if !seen[at] {
			seen[at] = true
			paths = append(paths, at)
		}
	}
	slices.Sort(paths)
	return paths, len(old)
}

// Clear deletes them. Running it again is harmless.
func Clear(ctx context.Context, dst core.PathRemover, paths []string) error {
	for list := range slices.Chunk(paths, clearBatch) {
		for try := 1; ; try++ {
			err := dst.RemovePaths(ctx, list)
			if err == nil {
				break
			}
			if try == 3 || ctx.Err() != nil || !passing(err) {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(try) * retryWait):
			}
		}
	}
	return nil
}
