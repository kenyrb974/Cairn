package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"

	"github.com/kenyrb974/cairn/sdk/protocol"
)

// The files of a server travel in pieces, that Cairn asks for or hands over.
// An extension only sees an io.Reader each way.

var errAbandoned = errors.New("Cairn gave up on these files")

// stream is what Cairn reads (r) or writes (w), one piece at a time.
type stream struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	r      io.ReadCloser
	w      *io.PipeWriter
	done   chan struct{} // closed when Unpack returned err
	err    error
}

func (c *Cairn) stream(id int64) (*stream, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.streams[id]; s != nil {
		return s, nil
	}
	return nil, Refused("no such stream")
}

func (c *Cairn) keep(id int64, s *stream) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.streams[id] != nil {
		return Refused("this stream is already open")
	}
	if c.streams == nil {
		c.streams = map[int64]*stream{}
	}
	c.streams[id] = s
	return nil
}

func (c *Cairn) drop(id int64) {
	c.mu.Lock()
	s := c.streams[id]
	delete(c.streams, id)
	c.mu.Unlock()
	if s == nil {
		return
	}
	s.cancel() // first: a read in progress may wait for it
	if s.w != nil {
		s.w.CloseWithError(errAbandoned) // nothing when it already ended well
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.r != nil {
		s.r.Close()
	}
}

func (k *Connector) files(ctx context.Context, c *Cairn, m *protocol.Message) (any, error) {
	var p protocol.StreamParams
	if err := json.Unmarshal(m.Params, &p); err != nil {
		return nil, err
	}
	switch m.Method {
	case protocol.MethodFilesOpen:
		if k.OpenBackup == nil {
			return nil, Refused("this extension does not give the files of its servers")
		}
		// The files are read after this answer: their context lasts until
		// Cairn closes them.
		// Kept first: Cairn may give up while they open.
		sctx, cancel := context.WithCancel(ctx)
		s := &stream{cancel: cancel}
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := c.keep(p.Stream, s); err != nil {
			cancel()
			return nil, err
		}
		r, err := k.OpenBackup(sctx, c, p.Server, p.Backup)
		if err == nil && r == nil {
			err = errors.New("OpenBackup returned nothing")
		}
		s.r = r
		return struct{}{}, err // Cairn closes it, open or not
	case protocol.MethodFilesReceive:
		if k.Unpack == nil {
			return nil, Refused("this extension does not write in its servers")
		}
		sctx, cancel := context.WithCancel(ctx)
		pr, pw := io.Pipe()
		s := &stream{cancel: cancel, w: pw, done: make(chan struct{})}
		if err := c.keep(p.Stream, s); err != nil {
			cancel()
			return nil, err
		}
		go func() {
			defer close(s.done)
			s.err = safely(func() error { return k.Unpack(sctx, c, p.Server, p.Size, pr) })
			pr.CloseWithError(io.ErrClosedPipe) // wakes a write nobody will read
		}()
		return struct{}{}, nil
	case protocol.MethodFilesClose:
		c.drop(p.Stream)
		return struct{}{}, nil
	}

	s, err := c.stream(p.Stream)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case m.Method == protocol.MethodFilesRead && s.r != nil:
		b := make([]byte, protocol.MaxPiece)
		n, err := io.ReadFull(s.r, b)
		end := errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
		if err != nil && !end {
			return nil, err
		}
		return protocol.Piece{Data: b[:n], End: end}, nil
	case m.Method == protocol.MethodFilesWrite && s.w != nil:
		if _, err := s.w.Write(p.Data); err != nil {
			// Unpack returned. Without an error, it had all it wanted: an
			// archive ends with padding that nobody has to read.
			<-s.done
			return struct{}{}, s.err
		}
		return struct{}{}, nil
	case m.Method == protocol.MethodFilesDone && s.w != nil:
		s.w.Close()
		<-s.done
		return struct{}{}, s.err
	}
	return nil, Refused("this stream does not go that way")
}
