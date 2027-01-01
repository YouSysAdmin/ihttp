package rules

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/yousysadmin/ihttp/internal/core/gqlmsg"
	"github.com/yousysadmin/ihttp/internal/core/httpmsg"
	"github.com/yousysadmin/ihttp/internal/models/project"
)

// Recorded is one exchange of the log that a replay can answer with. The
// request half is what it is found by.
type Recorded struct {
	ID          string
	Method      string
	URL         string
	ContentType string
	Body        []byte
}

// Library is the log as a replay rule reads it. An interface, since the
// log is built on the package this one is a part of.
type Library interface {
	// Recordings calls fn with each answered exchange query selects,
	// oldest first. Body is only good until fn returns.
	Recordings(ctx context.Context, query string, fn func(Recorded)) error

	// Recording builds the response of one of them.
	Recording(ctx context.Context, id string) (*http.Response, error)
}

// replayTimeout bounds reading the log for a rule.
const replayTimeout = 30 * time.Second

// replay is one rule's recordings, read from the log once and then kept,
// so what the rule answers does not become what it answers with.
type replay struct {
	mu     sync.Mutex
	loaded bool

	// byKey lists entry ids by what a request is found by, and next says
	// which one is due.
	byKey map[string][]string
	next  map[string]int
}

type replays struct {
	mu   sync.Mutex
	byID map[string]*replay
}

func (r *replays) of(id string) *replay {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.byID == nil {
		r.byID = make(map[string]*replay)
	}

	if r.byID[id] == nil {
		r.byID[id] = &replay{}
	}

	return r.byID[id]
}

func (r *replays) forget(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	delete(r.byID, id)
}

func (r *replays) clear() {
	r.mu.Lock()
	defer r.mu.Unlock()

	clear(r.byID)
}

// SetLibrary gives the replay rules the log to read. Without one they
// find nothing.
func (s *Service) SetLibrary(l Library) {
	s.library = l
}

// replayKeys is what a request is looked up by, the closest match first:
// the same body at the same URL, then the same URL, then the same path
// whatever the query. A GraphQL operation is a part of each, since every
// one of them is a POST to the same place.
func replayKeys(method string, u *url.URL, contentType string, body []byte) [3]string {
	var gql string
	if op, ok := gqlmsg.Detect(contentType, body); ok {
		gql = op.Type + " " + op.Name
	}

	path := fmt.Sprintf("%s %s://%s%s %s", method, u.Scheme, u.Host, cmp.Or(u.EscapedPath(), "/"), gql)
	full := path + " ?" + u.Query().Encode()

	return [3]string{
		fmt.Sprintf("%s %x", full, sha256.Sum256(body)),
		full,
		path,
	}
}

// find answers with the recording due for a request, and a function that
// moves on to the one after it, to be called when it is used.
func (s *Service) find(rule project.Rule, method string, urls []*url.URL, contentType string, body []byte) (id string, take func()) {
	if s.library == nil {
		return "", nil
	}

	r := s.replays.of(rule.ID)

	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.loaded {
		if err := r.load(s.library, rule.Action.Query); err != nil {
			s.log.Warn("rules: read the log for a replay", "rule", rule.Name, "err", err)

			return "", nil
		}

		s.log.Debug("rules: replay loaded", "rule", rule.Name, "keys", len(r.byKey))
	}

	for _, u := range urls {
		for _, key := range replayKeys(method, u, contentType, body) {
			list := r.byKey[key]
			if len(list) == 0 {
				continue
			}

			return list[min(r.next[key], len(list)-1)], func() {
				r.mu.Lock()
				defer r.mu.Unlock()

				r.next[key]++
			}
		}
	}

	return "", nil
}

func (r *replay) load(from Library, query string) error {
	// Not the request's context: the client that asked first may give up,
	// and the next one would start over.
	ctx, cancel := context.WithTimeout(context.Background(), replayTimeout)
	defer cancel()

	r.byKey = make(map[string][]string)
	r.next = make(map[string]int)

	err := from.Recordings(ctx, query, func(rec Recorded) {
		u, err := url.Parse(rec.URL)
		if err != nil {
			return
		}

		for _, key := range replayKeys(rec.Method, u, rec.ContentType, rec.Body) {
			r.byKey[key] = append(r.byKey[key], rec.ID)
		}
	})
	if err != nil {
		return err
	}

	r.loaded = true

	return nil
}

// replayResponse answers a request from the log. A nil response with a
// nil take is a request with no recording that the rule lets through.
// asked is the URL before any rule rewrote it: a recording is usually of
// that one, and of the rewritten one when the rewrite was on back then.
func (s *Service) replayResponse(req *http.Request, asked *url.URL, rule project.Rule) (res *http.Response, take func()) {
	body, _, err := httpmsg.ReadBody(req.Body, 1<<62)
	if err != nil {
		s.log.Warn("rules: read request body for a replay", "err", err)

		return nil, nil
	}

	req.Body = httpmsg.Replace(body)

	id, take := s.find(rule, req.Method, []*url.URL{asked, req.URL}, req.Header.Get("Content-Type"), body)
	if id != "" {
		ctx, cancel := context.WithTimeout(req.Context(), replayTimeout)
		defer cancel()

		res, err := s.library.Recording(ctx, id)
		if err == nil {
			res.Request = req

			return res, take
		}

		// Deleted since, most likely.
		s.log.Debug("rules: recording is gone", "rule", rule.Name, "id", id, "err", err)
	}

	if !rule.Action.Strict {
		return nil, nil
	}

	return blockResponse(project.RuleAction{}, rule.Name,
		fmt.Sprintf("nothing recorded for %s %s", req.Method, asked)), func() {}
}
