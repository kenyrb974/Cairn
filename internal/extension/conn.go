package extension

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/sdk/protocol"
)

const (
	requestRate   = 50.0 // per second
	requestBurst  = 100.0
	maxConcurrent = 8   // requests of the extension being answered
	maxNoise      = 100 // lines on standard output that are not messages
	writeTimeout  = 10 * time.Second
)

func itoa(n int) string { return strconv.Itoa(n) }

// conn carries messages both ways over the extension's standard streams.
// Whatever the extension sends, conn answers, refuses or ends: it never
// blocks Cairn.
type conn struct {
	handle func(ctx context.Context, m *protocol.Message) (any, *protocol.Error)
	noise  func(line string)
	now    func() time.Time

	out    chan []byte
	ctx    context.Context
	cancel context.CancelCauseFunc

	mu      sync.Mutex
	next    int64
	pending map[int64]chan *protocol.Message
	slots   chan struct{}
}

var errClosed = errors.New("l'extension a fermé la communication")

func newConn(ctx context.Context, w io.Writer, r io.Reader, now func() time.Time,
	handle func(context.Context, *protocol.Message) (any, *protocol.Error), noise func(string)) *conn {
	c := &conn{handle: handle, noise: noise, now: now, out: make(chan []byte, 32),
		pending: map[int64]chan *protocol.Message{}, slots: make(chan struct{}, maxConcurrent)}
	c.ctx, c.cancel = context.WithCancelCause(ctx)
	go c.write(w)
	go c.read(r)
	return c
}

func (c *conn) write(w io.Writer) {
	for {
		select {
		case <-c.ctx.Done():
			return
		case b := <-c.out:
			if _, err := w.Write(b); err != nil {
				c.cancel(errClosed)
				return
			}
		}
	}
}

// send queues a message. An extension that stops reading is cut off.
func (c *conn) send(m *protocol.Message) error {
	m.JSONRPC = "2.0"
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(b) > protocol.MaxMessage {
		return &protocol.Error{Code: protocol.CodeQuota, Message: "message too large: ask for fewer items"}
	}
	t := time.NewTimer(writeTimeout)
	defer t.Stop()
	select {
	case c.out <- append(b, '\n'):
		return nil
	case <-c.ctx.Done():
		return context.Cause(c.ctx)
	case <-t.C:
		err := errors.New("l'extension ne lit plus ses messages")
		c.cancel(err)
		return err
	}
}

func (c *conn) read(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), protocol.MaxMessage+1)
	limit := newBucket(requestRate, requestBurst)
	noise := 0
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var m protocol.Message
		if err := json.Unmarshal(line, &m); err != nil || m.JSONRPC != "2.0" {
			if noise++; noise > maxNoise {
				c.cancel(errors.New("elle écrit autre chose que des messages sur sa sortie standard"))
				return
			}
			c.noise(string(line[:min(len(line), maxLogLine)]))
			continue
		}
		switch {
		case m.Method == "" && m.ID != nil:
			c.mu.Lock()
			ch := c.pending[*m.ID]
			delete(c.pending, *m.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- &m // buffered, one answer
			}
		case m.Method != "" && m.ID != nil:
			// Refusals are answered from here only while there is room:
			// an extension that floods without reading gets nothing.
			if !limit.take(c.now()) {
				c.refuse(&m, "too many requests per second")
				continue
			}
			select {
			case c.slots <- struct{}{}:
				go func() {
					defer func() { <-c.slots }()
					c.answer(&m)
				}()
			default:
				c.refuse(&m, "too many requests at once")
			}
		}
	}
	if err := sc.Err(); errors.Is(err, bufio.ErrTooLong) {
		c.cancel(fmt.Errorf("elle a envoyé un message de plus de %d Mio", protocol.MaxMessage>>20))
		return
	}
	c.cancel(errClosed)
}

func (c *conn) refuse(m *protocol.Message, why string) {
	b, _ := json.Marshal(protocol.Message{JSONRPC: "2.0", ID: m.ID, Error: &protocol.Error{Code: protocol.CodeRateLimited, Message: why}})
	select {
	case c.out <- append(b, '\n'):
	default:
	}
}

func (c *conn) answer(m *protocol.Message) {
	res := &protocol.Message{ID: m.ID}
	func() {
		defer func() {
			if v := recover(); v != nil {
				c.noise(fmt.Sprintf("erreur interne de Cairn sur %s : %v", m.Method, v))
				res.Result, res.Error = nil, &protocol.Error{Code: protocol.CodeInternal, Message: "internal error"}
			}
		}()
		ctx, cancel := context.WithTimeout(c.ctx, 30*time.Second)
		defer cancel()
		v, perr := c.handle(ctx, m)
		if perr != nil {
			res.Error = perr
			return
		}
		b, err := json.Marshal(v)
		if err != nil {
			res.Error = &protocol.Error{Code: protocol.CodeInternal, Message: "internal error"}
			return
		}
		res.Result = b
	}()
	var perr *protocol.Error
	if err := c.send(res); errors.As(err, &perr) {
		_ = c.send(&protocol.Message{ID: m.ID, Error: perr})
	}
}

// call sends a request and decodes its answer into out (nil: ignored).
func (c *conn) call(ctx context.Context, method string, params, out any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	ch := make(chan *protocol.Message, 1)
	c.mu.Lock()
	c.next++
	id := c.next
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()
	if err := c.send(&protocol.Message{ID: &id, Method: method, Params: raw}); err != nil {
		return err
	}
	select {
	case m := <-ch:
		if m.Error != nil {
			return m.Error
		}
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(m.Result, out); err != nil {
			return fmt.Errorf("réponse à %s illisible : %w", method, err)
		}
		return nil
	case <-ctx.Done():
		return fmt.Errorf("pas de réponse à %s : %w", method, ctx.Err())
	case <-c.ctx.Done():
		select { // the answer may have come just before the end
		case m := <-ch:
			if m.Error == nil && out == nil {
				return nil
			}
		default:
		}
		return context.Cause(c.ctx)
	}
}
