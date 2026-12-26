package extension

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// The files of a server an extension brought, to copy it to another one or
// the other way round. They go through the messages of the program, by
// pieces: it gets no path, no address and no key of Cairn. What it gives is
// read like the archive of a stranger, by internal/transfer.

// pieceTimeout is how long the program may take over one piece. It may be
// sending the previous ones to its own system.
const pieceTimeout = 10 * time.Minute

var streams atomic.Int64

// Files copies the servers of an extension. false when it may not.
func (s *Supervisor) Files(id string) (core.Mover, bool) {
	ses := s.session(id)
	if ses == nil || !ses.can(PermFiles) || !ses.can(PermVault) || !ses.can(PermProvide) {
		return nil, false
	}
	return &connector{s, id, PermFiles, PermProvide}, true
}

func (c *connector) Place(_ context.Context, srv core.Server) (core.Place, error) {
	return &place{vault{connector{c.s, c.id, PermVault, PermProvide}, srv.Ref.ID}, connector{c.s, c.id, PermFiles, PermProvide}}, nil
}

// place is a vault whose files can be read and written.
type place struct {
	vault
	files connector
}

func (p *place) DeleteSnapshot(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, pieceTimeout)
	defer cancel()
	if err := p.files.ask(ctx, protocol.MethodBackupDelete, protocol.BackupParams{Server: p.of, Backup: id}, nil); err != nil {
		return err
	}
	p.refresh(ctx)
	return nil
}

func (p *place) OpenSnapshot(ctx context.Context, id string) (io.ReadCloser, error) {
	r := &reader{ctx: ctx, c: &p.files, id: streams.Add(1)}
	if err := r.c.piece(ctx, protocol.MethodFilesOpen, protocol.StreamParams{Stream: r.id, Server: p.of, Backup: id}, nil); err != nil {
		r.Close()
		return nil, err
	}
	return r, nil
}

// Unpack sends the archive, and waits until all of it is written.
func (p *place) Unpack(ctx context.Context, size int64, r io.Reader) error {
	c, id := &p.files, streams.Add(1)
	defer c.release(ctx, id)
	if err := c.piece(ctx, protocol.MethodFilesReceive, protocol.StreamParams{Stream: id, Server: p.of, Size: size}, nil); err != nil {
		return err
	}
	b, sent := make([]byte, protocol.MaxPiece), int64(0)
	for {
		n, err := io.ReadFull(r, b)
		if n > 0 {
			sent += int64(n)
			if err := c.piece(ctx, protocol.MethodFilesWrite, protocol.StreamParams{Stream: id, Data: b[:n]}, nil); err != nil {
				return err
			}
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	if sent != size {
		return fmt.Errorf("archive de %d octets, %d attendus", sent, size)
	}
	return c.ask(ctx, protocol.MethodFilesDone, protocol.StreamParams{Stream: id}, nil)
}

func (c *connector) piece(ctx context.Context, method string, p protocol.StreamParams, out any) error {
	ctx, cancel := context.WithTimeout(ctx, pieceTimeout)
	defer cancel()
	return c.ask(ctx, method, p, out)
}

// release lets the program forget a stream, even when ctx is over.
func (c *connector) release(ctx context.Context, id int64) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = c.ask(ctx, protocol.MethodFilesClose, protocol.StreamParams{Stream: id}, nil)
}

type reader struct {
	ctx  context.Context
	c    *connector
	id   int64
	left []byte
	end  bool
	shut bool
}

func (r *reader) Read(b []byte) (int, error) {
	for empty := 0; len(r.left) == 0; empty++ {
		if r.end {
			return 0, io.EOF
		}
		if empty > 100 {
			return 0, io.ErrNoProgress
		}
		var got protocol.Piece
		if err := r.c.piece(r.ctx, protocol.MethodFilesRead, protocol.StreamParams{Stream: r.id}, &got); err != nil {
			r.end = true
			return 0, err
		}
		r.left, r.end = got.Data, got.End
	}
	n := copy(b, r.left)
	r.left = r.left[n:]
	return n, nil
}

func (r *reader) Close() error {
	if !r.shut {
		r.shut = true
		r.c.release(r.ctx, r.id)
	}
	return nil
}
