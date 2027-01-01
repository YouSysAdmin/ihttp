package rules

import (
	"context"
	"net/http"
	"time"

	"github.com/yousysadmin/ihttp/internal/core/filter"
	"github.com/yousysadmin/ihttp/internal/models/project"
	"github.com/yousysadmin/ihttp/internal/proxy"
)

// handshakeKey carries the request that opened a WebSocket as the client
// sent it, before any rule rewrote it: that is what the WebSocket rules
// are matched against.
type handshakeKey struct{}

// WSWants implements proxy.WebSocketEditor.
func (s *Service) WSWants(handshake *http.Request, dir proxy.WSDirection) bool {
	return len(s.socketRules(handshake, dir)) > 0
}

// WSEdit implements proxy.WebSocketEditor. The rules are the ones in
// force now and not when the connection opened, since a connection can
// stand for hours.
func (s *Service) WSEdit(handshake *http.Request, m *proxy.WSMessage) (*proxy.WSMessage, error) {
	arrived := m.At

	for _, c := range s.socketRules(handshake, m.Direction) {
		if !c.matchesMessage(m.Payload) || !s.fire(c.Rule) {
			continue
		}

		a := c.Rule.Action

		switch a.Type {
		case project.ActionWSDrop:
			return nil, nil
		case project.ActionWSDelay:
			// From when it arrived, so a burst comes out late and not
			// slower and slower.
			if err := wait(handshake.Context(), time.Until(arrived.Add(time.Duration(a.DelayMS)*time.Millisecond))); err != nil {
				return nil, err
			}
		case project.ActionWSReplace:
			next := *m
			next.Payload = c.substitute(m.Payload, s.Expand)
			m = &next
		}
	}

	return m, nil
}

// socketRules are the WebSocket rules that select a connection and a
// direction.
func (s *Service) socketRules(handshake *http.Request, dir proxy.WSDirection) []Compiled {
	var out []Compiled

	req, _ := handshake.Context().Value(handshakeKey{}).(*http.Request)
	if req == nil {
		return nil
	}

	// A handshake has no body. Not read off the request all the same: both
	// directions ask at once, and it is one reader.
	subject := filter.NewHTTPSubject(filter.FromRequest(req, nil, "", time.Time{}), nil)

	for _, c := range s.rules() {
		a := c.Rule.Action
		if !a.Type.OnWebSocket() || (a.Direction != "" && a.Direction != string(dir)) {
			continue
		}

		if c.Matches(req, subject) {
			out = append(out, c)
		}
	}

	return out
}

// matchesMessage says whether the rule has anything to do to a payload.
func (c Compiled) matchesMessage(payload []byte) bool {
	if c.Rule.Action.Type != project.ActionWSReplace {
		return c.pattern == nil || c.pattern.Match(payload)
	}

	for _, sub := range c.subs {
		if sub.re.Match(payload) {
			return true
		}
	}

	return false
}

func wait(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

var _ proxy.WebSocketEditor = (*Service)(nil)
