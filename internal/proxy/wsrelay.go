package proxy

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yousysadmin/ihttp/internal/core/wsframe"
)

// WSDirection says which way a message went.
type WSDirection string

// The two directions. Out is what the client sent, in is what it got.
const (
	WSOut WSDirection = "out"
	WSIn  WSDirection = "in"
)

// WSMessage is one WebSocket message as it passed: a text or binary
// message put back together from its frames, or a control frame. Payload
// holds at most MaxBody bytes, Size the whole length.
type WSMessage struct {
	Seq         int
	Direction   WSDirection
	Opcode      wsframe.Opcode
	At          time.Time
	Size        int64
	Payload     []byte
	Truncated   bool
	Frames      int
	Compressed  bool
	CloseCode   int
	CloseReason string

	// What the proxy did to it. Edited went on with another payload, the
	// one here. Dropped did not go on. Injected came from no peer: it was
	// written with SendWebSocket.
	Edited   bool
	Dropped  bool
	Injected bool
}

// WebSocketHook is a Hook that is also told about the messages of a
// connection the proxy upgraded, each after it has gone to the peer. The
// calls come on the relay's own goroutines, so a hook must not block.
type WebSocketHook interface {
	WSOpened(ex *Exchange, subprotocol string)
	WSMessage(ex *Exchange, m *WSMessage)
	WSClosed(ex *Exchange, code int, reason string, err error)
}

// WebSocketEditor is a Hook that decides about the text and binary
// messages of a connection before they go on. handshake is the request
// that opened it, whose context ends with the connection.
type WebSocketEditor interface {
	// WSWants says whether the next message may have to change or wait.
	// It is asked as each one starts, since a relay that nobody wants a
	// message from forwards the frames as they arrive.
	WSWants(handshake *http.Request, dir WSDirection) bool

	// WSEdit answers with the message to send on, or nil to drop it. It
	// gets the whole payload, and may block for as long as the context of
	// the handshake stands: what comes behind waits in order, and pings
	// go by.
	WSEdit(handshake *http.Request, m *WSMessage) (*WSMessage, error)
}

// Why SendWebSocket refuses.
var (
	ErrNoWebSocket   = errors.New("proxy: the websocket connection is not open")
	ErrWebSocketBusy = errors.New("proxy: a message is still on its way, try again")
)

// flushWait is how long what is still in the line may take once its side
// is gone. Enough for a rule, and a message a person is reading is let go.
const flushWait = time.Second

// laneWait is how long an injected message waits for one that is passing
// through in fragments.
const laneWait = 5 * time.Second

// wsQueue is how many messages may wait behind one an editor holds
// before the relay stops reading that side.
const wsQueue = 1024

// wsPeer is the writing half of one side of the connection. More than
// one goroutine writes to it: the pump, the queue behind an editor, and
// whoever injects a message.
type wsPeer struct {
	// masked says the frames written to it must be: it is the server.
	masked bool

	// lane is held for a whole data message, which may be several frames
	// with control frames between them, and frame for one frame.
	lane  chan struct{}
	frame sync.Mutex
	bw    *bufio.Writer
	w     io.Writer
}

func newWSPeer(w io.Writer, masked bool) *wsPeer {
	return &wsPeer{
		masked: masked,
		lane:   make(chan struct{}, 1),
		bw:     bufio.NewWriterSize(w, 32<<10),
		w:      w,
	}
}

func (p *wsPeer) take(ctx context.Context) error {
	select {
	case p.lane <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *wsPeer) release() {
	<-p.lane
}

// write sends bytes that are whole frames already.
func (p *wsPeer) write(raw ...[]byte) error {
	p.frame.Lock()
	defer p.frame.Unlock()

	for _, b := range raw {
		if _, err := p.bw.Write(b); err != nil {
			return err
		}
	}

	return p.bw.Flush()
}

// send writes one frame of the proxy's own.
func (p *wsPeer) send(h wsframe.Header, payload []byte) error {
	p.frame.Lock()
	defer p.frame.Unlock()

	h.Masked, h.Mask = p.masked, [4]byte{}

	if err := wsframe.WriteFrame(p.bw, h, payload); err != nil {
		return err
	}

	return p.bw.Flush()
}

// pass copies one frame through as it is and answers with the first
// limit bytes of its payload, unmasked. The header and the payload reach
// the peer in one write.
func (p *wsPeer) pass(h wsframe.Header, src io.Reader, limit int64) ([]byte, error) {
	p.frame.Lock()
	defer p.frame.Unlock()

	if _, err := p.bw.Write(h.Raw); err != nil {
		return nil, err
	}

	keep := &prefixWriter{limit: int(min(limit, h.Length))}
	if _, err := io.CopyN(p.bw, io.TeeReader(src, keep), h.Length); err != nil {
		return nil, err
	}

	if err := p.bw.Flush(); err != nil {
		return nil, err
	}

	if h.Masked {
		wsframe.Unmask(h.Mask, 0, keep.buf)
	}

	return keep.buf, nil
}

// wsItem is one thing in the queue behind an editor: a message, the raw
// bytes of a close frame that must not overtake one, or a mark that is
// closed when everything before it is gone.
type wsItem struct {
	m    *WSMessage
	head wsframe.Header
	edit bool
	raw  []byte
	mark chan struct{}
}

// wsLine is the queue of one direction. pending counts what has not been
// delivered, and only the pump adds, so zero there means the line is
// empty and stays so.
type wsLine struct {
	items   chan wsItem
	pending atomic.Int64
}

func (l *wsLine) push(ctx context.Context, it wsItem) error {
	l.pending.Add(1)

	select {
	case l.items <- it:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// drain waits until everything queued has been delivered.
func (l *wsLine) drain(ctx context.Context) error {
	if l.pending.Load() == 0 {
		return nil
	}

	mark := make(chan struct{})
	if err := l.push(ctx, wsItem{mark: mark}); err != nil {
		return err
	}

	select {
	case <-mark:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// wsRelay carries frames both ways between a client and a server, and
// tells the hooks about each message. A frame goes through as it was,
// header and all, unless an editor asked for the message it belongs to.
type wsRelay struct {
	p       *Proxy
	ex      *Exchange
	hooks   []WebSocketHook
	editors []WebSocketEditor
	limit   int64

	handshake *http.Request
	cancel    context.CancelFunc

	client, server *wsPeer

	seq atomic.Int64

	mu        sync.Mutex
	closeCode int
	closeText string
	closeSeen bool
}

func newWSRelay(p *Proxy, ex *Exchange, handshake *http.Request, client, server io.Writer, limit int64) *wsRelay {
	ctx, cancel := context.WithCancel(handshake.Context())

	return &wsRelay{
		p: p, ex: ex, hooks: hooksAs[WebSocketHook](p), editors: hooksAs[WebSocketEditor](p), limit: limit,
		handshake: handshake.WithContext(ctx), cancel: cancel,
		client: newWSPeer(client, false), server: newWSPeer(server, true),
	}
}

// run pumps until either side ends, then closes both. It answers with
// the close code and reason the first close frame carried, and the error
// that ended the relay when it was not a clean end.
func (r *wsRelay) run(client, server io.ReadWriteCloser) (code int, reason string, err error) {
	var (
		wg   sync.WaitGroup
		errs [4]error
	)

	ctx := r.handshake.Context()

	closeBoth := sync.OnceFunc(func() {
		r.cancel()
		_ = client.Close()
		_ = server.Close()
	})

	out := &wsLine{items: make(chan wsItem, wsQueue)}
	in := &wsLine{items: make(chan wsItem, wsQueue)}

	for i, fn := range []func() error{
		func() error { return r.pumpAndFlush(ctx, WSOut, client, r.server, out) },
		func() error { return r.pumpAndFlush(ctx, WSIn, server, r.client, in) },
		func() error { return r.deliverAll(ctx, r.server, out) },
		func() error { return r.deliverAll(ctx, r.client, in) },
	} {
		wg.Go(func() {
			errs[i] = fn()
			closeBoth()
		})
	}

	wg.Wait()

	r.mu.Lock()
	code, reason = r.closeCode, r.closeText
	if !r.closeSeen {
		code = wsframe.NoStatus
	}

	r.mu.Unlock()

	for _, e := range errs {
		if e != nil && !isClosed(e) {
			return code, reason, e
		}
	}

	return code, reason, nil
}

// isClosed reports an error that is a connection ending, not a fault.
func isClosed(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, context.Canceled)
}

// wants asks the editors about the message that starts with h. A
// compressed one is opaque to them and goes by.
func (r *wsRelay) wants(dir WSDirection, h wsframe.Header) bool {
	if h.RSV1 {
		return false
	}

	for _, e := range r.editors {
		if e.WSWants(r.handshake, dir) {
			return true
		}
	}

	return false
}

// pumpAndFlush is pump, and then the line behind it: a client that sends
// its last message and hangs up has still sent it.
func (r *wsRelay) pumpAndFlush(ctx context.Context, dir WSDirection, src io.Reader, to *wsPeer, line *wsLine) error {
	err := r.pump(ctx, dir, src, to, line)

	ctx, cancel := context.WithTimeout(ctx, flushWait)
	defer cancel()

	_ = line.drain(ctx)

	return err
}

// pump relays one direction. Each message goes one of two ways. Passed,
// its frames are copied to the peer as they come. Gathered, because an
// editor wants it or one it wants is still in the line ahead, it is read
// whole and queued. One too large to gather is passed after all.
//
// A frame the parser refuses is not the proxy's to judge: the direction
// degrades to a plain copy so the peers keep talking, and the error is
// what run reports.
func (r *wsRelay) pump(ctx context.Context, dir WSDirection, src io.Reader, to *wsPeer, line *wsLine) error {
	br := bufio.NewReaderSize(src, 32<<10)
	asm := wsframe.NewAssembler(r.limit)

	var (
		gather bool
		edit   bool
		first  wsframe.Header
	)

	// spill sends on what was gathered of a message that turned out not
	// to be for the editors. The rest of it is passed.
	spill := func() error {
		if err := line.drain(ctx); err != nil {
			return err
		}

		if !gather {
			return nil
		}

		gather = false

		if err := to.take(ctx); err != nil {
			return err
		}

		if !asm.Started() {
			return nil
		}

		head := first
		head.Fin = false

		return to.send(head, asm.Payload())
	}

	degrade := func(raw []byte) {
		if spill() != nil || to.write(raw) != nil {
			return
		}

		// Around the buffer, which the write above left empty.
		_, _ = io.Copy(to.w, br)
	}

	for {
		h, err := wsframe.ReadHeader(br)
		if err != nil {
			if errors.Is(err, wsframe.ErrProtocol) {
				r.p.log.Debug("proxy: websocket frame not understood, relaying bytes", "err", err)
				degrade(h.Raw)
			}

			return err
		}

		if h.Opcode.IsControl() {
			if err := r.control(ctx, dir, h, br, to, line); err != nil {
				return err
			}

			continue
		}

		if err := asm.Begin(h); err != nil {
			r.p.log.Debug("proxy: websocket fragments out of order, relaying bytes", "err", err)
			degrade(h.Raw)

			return err
		}

		if h.Opcode != wsframe.Continuation {
			first = h
			edit = r.wants(dir, h)
			gather = edit || line.pending.Load() > 0

			if !gather {
				if err := to.take(ctx); err != nil {
					return err
				}
			}
		}

		if gather && int64(len(asm.Payload()))+h.Length > r.limit {
			r.p.log.Debug("proxy: websocket message too large to hold, passing it", "id", r.ex.ID)

			if err := spill(); err != nil {
				return err
			}
		}

		if !gather {
			kept, err := to.pass(h, br, r.limit)
			if err != nil {
				return err
			}

			asm.Append(kept, h.Length)

			if h.Fin {
				to.release()
				r.emit(messageOf(dir, asm.Finish()))
			}

			continue
		}

		payload := make([]byte, h.Length)
		if _, err := io.ReadFull(br, payload); err != nil {
			return err
		}

		if h.Masked {
			wsframe.Unmask(h.Mask, 0, payload)
		}

		asm.Append(payload, h.Length)

		if h.Fin {
			m := messageOf(dir, asm.Finish())
			m.At = time.Now()

			if err := line.push(ctx, wsItem{m: m, head: first, edit: edit}); err != nil {
				return err
			}
		}
	}
}

func messageOf(dir WSDirection, m wsframe.Message) *WSMessage {
	return &WSMessage{
		Direction: dir, Opcode: m.Opcode, Size: m.Size, Payload: m.Payload,
		Truncated: m.Truncated, Frames: m.Frames, Compressed: m.Compressed,
	}
}

// control forwards a ping, a pong or a close. The first two go at once,
// whatever waits in the line: a peer that gets no pong closes the
// connection, and the message being read by a person goes with it. A
// close is the last word, so it waits its turn.
func (r *wsRelay) control(ctx context.Context, dir WSDirection, h wsframe.Header, br *bufio.Reader, to *wsPeer, line *wsLine) error {
	payload := make([]byte, h.Length)
	if _, err := io.ReadFull(br, payload); err != nil {
		return err
	}

	raw := append(bytes.Clone(h.Raw), payload...)

	if h.Masked {
		wsframe.Unmask(h.Mask, 0, payload)
	}

	m := &WSMessage{Direction: dir, Opcode: h.Opcode, Size: h.Length, Payload: payload, Frames: 1}

	if h.Opcode == wsframe.Close {
		m.CloseCode, m.CloseReason = wsframe.ParseClose(payload)
		r.noteClose(m.CloseCode, m.CloseReason)

		if line.pending.Load() > 0 {
			return line.push(ctx, wsItem{m: m, raw: raw})
		}
	}

	if err := to.write(raw); err != nil {
		return err
	}

	r.emit(m)

	return nil
}

// deliverAll works through the line of one direction until the relay
// ends.
func (r *wsRelay) deliverAll(ctx context.Context, to *wsPeer, line *wsLine) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case it := <-line.items:
			if err := r.deliver(ctx, to, it); err != nil {
				return err
			}

			line.pending.Add(-1)

			if it.mark != nil {
				close(it.mark)
			}
		}
	}
}

func (r *wsRelay) deliver(ctx context.Context, to *wsPeer, it wsItem) error {
	switch {
	case it.mark != nil:
		return nil
	case it.raw != nil:
		if err := to.write(it.raw); err != nil {
			return err
		}

		r.emit(it.m)

		return nil
	}

	m := it.m

	if it.edit {
		for _, e := range r.editors {
			next, err := e.WSEdit(r.handshake, m)
			if err != nil {
				return err
			}

			if next == nil {
				m.Dropped = true
				r.emit(m)

				return nil
			}

			m = next
		}
	}

	if !bytes.Equal(m.Payload, it.m.Payload) {
		m.Edited = true
	}

	m.Size, m.Frames = int64(len(m.Payload)), 1

	if err := to.take(ctx); err != nil {
		return err
	}
	defer to.release()

	it.head.Fin = true

	if err := to.send(it.head, m.Payload); err != nil {
		return err
	}

	r.emit(m)

	return nil
}

// inject writes a message of the operator's own to one side.
func (r *wsRelay) inject(ctx context.Context, dir WSDirection, op wsframe.Opcode, payload []byte) error {
	r.mu.Lock()
	closing := r.closeSeen
	r.mu.Unlock()

	if closing || r.handshake.Context().Err() != nil {
		return ErrNoWebSocket
	}

	to := r.server
	if dir == WSIn {
		to = r.client
	}

	ctx, cancel := context.WithTimeout(ctx, laneWait)
	defer cancel()

	if err := to.take(ctx); err != nil {
		return ErrWebSocketBusy
	}
	defer to.release()

	if err := to.send(wsframe.Header{Fin: true, Opcode: op}, payload); err != nil {
		return ErrNoWebSocket
	}

	r.emit(&WSMessage{
		Direction: dir, Opcode: op, Size: int64(len(payload)), Payload: payload, Frames: 1, Injected: true,
	})

	return nil
}

// SendWebSocket writes a message into an open connection, named by the id
// of its exchange: out to the server as if the client had sent it, in to
// the client as if the server had. It goes past the editors, and the
// hooks are told about it like any other.
func (p *Proxy) SendWebSocket(ctx context.Context, id string, dir WSDirection, op wsframe.Opcode, payload []byte) error {
	v, ok := p.relays.Load(id)
	if !ok {
		return ErrNoWebSocket
	}

	return v.(*wsRelay).inject(ctx, dir, op, payload)
}

func (r *wsRelay) noteClose(code int, reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.closeSeen {
		r.closeSeen = true
		r.closeCode = code
		r.closeText = reason
	}
}

func (r *wsRelay) emit(m *WSMessage) {
	m.Seq = int(r.seq.Add(1))
	m.At = time.Now()

	for _, h := range r.hooks {
		h.WSMessage(r.ex, m)
	}
}

// prefixWriter keeps the first limit bytes written to it and lets the rest go by.
type prefixWriter struct {
	limit int
	buf   []byte
}

func (w *prefixWriter) Write(b []byte) (int, error) {
	if room := w.limit - len(w.buf); room > 0 {
		w.buf = append(w.buf, b[:min(room, len(b))]...)
	}

	return len(b), nil
}
