package intercept

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/yousysadmin/ihttp/internal/core/filter"
	"github.com/yousysadmin/ihttp/internal/core/httpmsg"
	"github.com/yousysadmin/ihttp/internal/core/ids"
	"github.com/yousysadmin/ihttp/internal/core/wsframe"
	projectmodels "github.com/yousysadmin/ihttp/internal/models/project"
	"github.com/yousysadmin/ihttp/internal/proxy"
)

// WSWants implements proxy.WebSocketEditor.
func (s *Service) WSWants(_ *http.Request, _ proxy.WSDirection) bool {
	active := s.projects.Active()

	return active != nil && active.Project.Settings.Intercept.MessagesEnabled
}

// WSEdit implements proxy.WebSocketEditor. It blocks until the console
// answers or the connection ends. What arrives meanwhile the same way
// waits its turn, and the other way goes on.
func (s *Service) WSEdit(handshake *http.Request, m *proxy.WSMessage) (*proxy.WSMessage, error) {
	ctx := handshake.Context()
	ex := proxy.ExchangeFromContext(ctx)
	active := s.projects.Active()

	if ex == nil || active == nil || !active.Project.Settings.Intercept.MessagesEnabled {
		return m, nil
	}

	if active.InterceptMessage != nil {
		ok, err := filter.Match(active.InterceptMessage, filter.MessageSubject{
			HTTPSubject: filter.NewHTTPSubject(filter.FromRequest(handshake, nil, ex.ID, ex.Started), nil),
			Msg:         filter.Message{Direction: string(m.Direction), Opcode: m.Opcode.String(), Payload: m.Payload},
		})
		if err != nil {
			return nil, fmt.Errorf("intercept: message filter: %w", err)
		}

		if !ok {
			return m, nil
		}
	}

	id := ids.New()
	p := &pending[*proxy.WSMessage]{
		item:   m,
		view:   messageView(id, ex.ID, handshake, m),
		answer: make(chan *proxy.WSMessage),
		done:   make(chan struct{}),
	}

	s.mu.Lock()
	s.messages[id] = p
	s.mu.Unlock()

	s.bus.Emit("intercept.message", p.view)
	s.log.Debug("intercept: holding message", "id", id, "entry", ex.ID, "direction", m.Direction, "bytes", len(m.Payload))

	defer func() {
		close(p.done)
		s.mu.Lock()
		delete(s.messages, id)
		s.mu.Unlock()
		s.bus.Emit("intercept.done", map[string]string{"id": id, "kind": string(KindMessage)})
	}()

	// Asked again for the same reason as in Request.
	if !s.stillHolds(active, func(i projectmodels.InterceptSettings) bool { return i.MessagesEnabled }) {
		return m, nil
	}

	select {
	case mod := <-p.answer:
		s.log.Debug("intercept: message answered", "id", id, "dropped", mod == nil,
			"held_for", time.Since(p.view.ReceivedAt).Round(time.Millisecond))

		return mod, nil
	case <-ctx.Done():
		s.log.Debug("intercept: the connection of a held message ended", "id", id)

		return nil, context.Cause(ctx)
	}
}

var _ proxy.WebSocketEditor = (*Service)(nil)

// messageView is the wire shape of a held message and the handshake of
// its connection.
func messageView(id, entryID string, handshake *http.Request, m *proxy.WSMessage) Item {
	return Item{
		ID:         id,
		Kind:       KindMessage,
		ReceivedAt: time.Now(),
		EntryID:    entryID,
		Request: &Request{
			Method:  handshake.Method,
			URL:     handshake.URL.String(),
			Proto:   handshake.Proto,
			Headers: httpmsg.FromHTTP(handshake.Header),
		},
		Message: &Message{
			Direction:     string(m.Direction),
			Opcode:        m.Opcode.String(),
			Payload:       m.Payload,
			PayloadBinary: m.Opcode == wsframe.Binary,
			PayloadSize:   len(m.Payload),
		},
	}
}

// ForwardMessage releases a waiting message, with another payload when in
// carries one.
func (s *Service) ForwardMessage(id string, in *ForwardMessage) error {
	s.mu.Lock()
	p, ok := s.messages[id]
	s.mu.Unlock()

	if !ok || !p.claimed.CompareAndSwap(false, true) {
		return ErrNotFound
	}

	out := *p.item
	if in != nil && in.Payload != nil {
		out.Payload = in.Payload
	}

	return p.reply(&out)
}

// DropMessage refuses a waiting message. Neither side is told.
func (s *Service) DropMessage(id string) error {
	s.mu.Lock()
	p, ok := s.messages[id]
	s.mu.Unlock()

	if !ok {
		return ErrNotFound
	}

	return p.reply(nil)
}

// reply hands the waiting goroutine its answer, unless it has gone.
func (p *pending[T]) reply(v T) error {
	select {
	case p.answer <- v:
		return nil
	case <-p.done:
		return ErrGone
	}
}

func (s *Service) releaseAllMessages() {
	s.mu.Lock()
	waiting := slices.Collect(maps.Values(s.messages))
	s.mu.Unlock()

	for _, p := range waiting {
		_ = p.reply(p.item)
	}
}
