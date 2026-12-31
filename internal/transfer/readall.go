package transfer

import (
	"archive/tar"
	"archive/zip"
	"compress/flate"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/kenyrb974/cairn/internal/core"
)

// ErrDamaged: the whole file was received, and it is not a sound archive.
// A reading that was cut, or refused, is another error.
var ErrDamaged = errors.New("archive abîmée")

// Reading is what an archive holds.
type Reading struct {
	Files int
	Bytes int64 // once unpacked
}

// ReadAll reads a snapshot to its end, checksums included, and keeps nothing.
func ReadAll(ctx context.Context, src core.Source, id string) (Reading, error) {
	var out Reading
	c := &watched{Source: src}
	err := walk(ctx, c, id, func(_ string, h *tar.Header, r io.Reader) error {
		n, err := io.Copy(io.Discard, r)
		out.Bytes += n
		if isFile(h) {
			out.Files++
		}
		return err
	})
	if err == nil || ctx.Err() != nil {
		return out, errors.Join(err, ctx.Err())
	}
	var corrupt flate.CorruptInputError
	switch {
	case errors.As(err, &corrupt), errors.Is(err, gzip.ErrChecksum), errors.Is(err, gzip.ErrHeader), errors.Is(err, tar.ErrHeader),
		errors.Is(err, zip.ErrChecksum), errors.Is(err, zip.ErrFormat),
		// The file ended as its server said, but not the archive: it was cut
		// where it is kept, not on the way.
		errors.Is(err, io.ErrUnexpectedEOF) && c.ended:
		return out, fmt.Errorf("%w : %w", ErrDamaged, err)
	}
	return out, err
}

// watched tells whether the whole file came.
type watched struct {
	core.Source
	ended bool
}

func (w *watched) OpenSnapshot(ctx context.Context, id string) (io.ReadCloser, error) {
	body, err := w.Source.OpenSnapshot(ctx, id)
	if err != nil {
		return nil, err
	}
	return &watchedBody{body, &w.ended}, nil
}

type watchedBody struct {
	io.ReadCloser
	ended *bool
}

func (b *watchedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF { // a connection that drops gives another error
		*b.ended = true
	}
	return n, err
}
