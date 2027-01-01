package rules

import (
	"sync"
	"time"

	"github.com/yousysadmin/ihttp/internal/models/project"
)

// Hits is what a rule has done since it was last armed: how many
// requests it matched, how many of those it acted on, and when it last
// did. A WebSocket rule counts messages.
//
// RUNTIME STATE, NEVER STORED, like the captured values. It starts again
// when the project is opened, when the rule is edited or switched on,
// and when somebody asks.
type Hits struct {
	ID      string    `json:"id"`
	Matched int       `json:"matched"`
	Fired   int       `json:"fired"`
	LastAt  time.Time `json:"last_at,omitzero"`
}

// hits counts by rule id.
type hits struct {
	mu   sync.Mutex
	byID map[string]Hits
}

// count notes a match and decides whether the rule acts on it: on every
// Nth when it says so, and no more than Times times.
func (h *hits) count(r project.Rule) (Hits, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.byID == nil {
		h.byID = make(map[string]Hits)
	}

	n := h.byID[r.ID]
	n.ID = r.ID
	n.Matched++

	fires := (r.Every <= 1 || n.Matched%r.Every == 0) && (r.Times <= 0 || n.Fired < r.Times)
	if fires {
		n.Fired++
		n.LastAt = time.Now()
	}

	h.byID[r.ID] = n

	return n, fires
}

func (h *hits) of(id string) Hits {
	h.mu.Lock()
	defer h.mu.Unlock()

	n := h.byID[id]
	n.ID = id

	return n
}

func (h *hits) forget(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	delete(h.byID, id)
}

func (h *hits) clear() {
	h.mu.Lock()
	defer h.mu.Unlock()

	clear(h.byID)
}

// Stats are the counts of the open project's rules, in their order.
func (s *Service) Stats() []Hits {
	compiled := s.rules()
	out := make([]Hits, 0, len(compiled))

	for _, c := range compiled {
		out = append(out, s.hits.of(c.Rule.ID))
	}

	return out
}

// Rearm starts a rule over, as if it had just been switched on: its
// count is zero and a replay reads the log again.
func (s *Service) Rearm(id string) {
	s.hits.forget(id)
	s.replays.forget(id)
}

// Reset forgets everything the rules have read and counted. Called when
// another project opens.
func (s *Service) Reset() {
	s.ClearVariables()
	s.hits.clear()
	s.replays.clear()
}

// fire counts a match and tells the listener about it.
func (s *Service) fire(r project.Rule) bool {
	n, ok := s.hits.count(r)

	if ok && s.onFire != nil {
		s.onFire(n)
	}

	return ok
}
