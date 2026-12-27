package pterodactyl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/httpx"
)

const (
	// downloadStall: a node that sends nothing for so long is gone, even if
	// the connection does not say so.
	downloadStall = 2 * time.Minute
	// downloadTries in a row without one more byte.
	downloadTries = 6
)

// download reads a backup of any size. A cut after hours does not lose them:
// it asks again for a signed address and goes on where it was. A store such as
// S3 starts there; a node sends everything again, and what was already read
// is dropped.
type download struct {
	p      *place
	ctx    context.Context
	id     string
	body   io.ReadCloser
	cancel context.CancelFunc
	at     int64 // read so far
	drop   int64 // to read again before going on
	size   int64 // -1 when not said
	missed int
	stall  time.Duration // for the tests
}

func (d *download) open() error {
	to, err := d.p.SnapshotURL(d.ctx, d.id)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(d.ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, to, nil)
	if err != nil {
		cancel()
		return errBackupURL
	}
	// The archive is wanted as it is, not unpacked on the way.
	req.Header.Set("Accept-Encoding", "identity")
	if d.at > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", d.at))
	}
	resp, err := d.p.send(req, "download of a backup")
	if err != nil {
		cancel()
		return err
	}
	size := resp.ContentLength
	d.drop = d.at
	if resp.StatusCode == http.StatusPartialContent {
		d.drop = 0
		if size >= 0 {
			size += d.at
		}
		if !strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", d.at)) {
			size = -2 // another part than the one asked for
		}
	}
	if d.at > 0 && size != d.size {
		resp.Body.Close()
		cancel()
		return errBackupChanged
	}
	d.body, d.cancel, d.size = resp.Body, cancel, size
	return nil
}

var errBackupChanged = errors.New("la sauvegarde a changé pendant sa lecture")

func (d *download) Read(b []byte) (int, error) {
	for len(b) > 0 {
		if d.body == nil {
			if err := d.again(); err != nil {
				return 0, err
			}
		}
		part := b
		if d.drop > 0 {
			part = b[:min(int64(len(b)), d.drop)]
		}
		stall := d.stall
		if stall == 0 {
			stall = downloadStall
		}
		watch := time.AfterFunc(stall, d.cancel)
		n, err := d.body.Read(part)
		watch.Stop()
		if d.drop > 0 {
			d.drop -= int64(n)
			n = 0
		}
		if n > 0 {
			d.at, d.missed = d.at+int64(n), 0
		}
		switch {
		case err == io.EOF && d.drop == 0 && (d.size < 0 || d.at == d.size):
			return n, io.EOF
		case err != nil && d.ctx.Err() != nil:
			return n, d.ctx.Err()
		case err != nil && d.size < 0: // nothing to compare the rest with
			return n, err
		case err != nil:
			d.Close()
		}
		if n > 0 {
			return n, nil
		}
	}
	return 0, nil
}

// again opens it once more, later and later.
func (d *download) again() error {
	for {
		if d.missed++; d.missed > downloadTries {
			return fmt.Errorf("the download of a backup was cut %d times in a row: %w", downloadTries, io.ErrUnexpectedEOF)
		}
		select {
		case <-d.ctx.Done():
			return d.ctx.Err()
		case <-time.After(d.p.wait << (d.missed - 1)):
		}
		err := d.open()
		var se *httpx.StatusError
		switch {
		case err == nil:
			return nil
		case errors.Is(err, errBackupChanged), errors.As(err, &se) && se.Code < 500 && se.Code != http.StatusTooManyRequests:
			return err
		}
	}
}

func (d *download) Close() error {
	if d.body == nil {
		return nil
	}
	d.cancel()
	err := d.body.Close()
	d.body = nil
	return err
}
