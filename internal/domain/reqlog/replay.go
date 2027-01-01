package reqlog

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/yousysadmin/ihttp/internal/core/filter"
	"github.com/yousysadmin/ihttp/internal/core/httpmsg"
	"github.com/yousysadmin/ihttp/internal/domain/project"
	"github.com/yousysadmin/ihttp/internal/domain/rules"
	projectmodels "github.com/yousysadmin/ihttp/internal/models/project"
	"github.com/yousysadmin/ihttp/internal/models/reqlog"
)

// Recordings implements rules.Library: the exchanges query selects that
// can be answered with again, saved or not, oldest first.
func (s *Service) Recordings(ctx context.Context, query string, fn func(rules.Recorded)) error {
	active := s.projects.Active()
	if active == nil {
		return project.ErrNoActiveProject
	}

	var expr filter.Expr
	if strings.TrimSpace(query) != "" {
		var err error
		if expr, err = filter.Parse(query); err != nil {
			return err
		}
	}

	return s.store.Each(ctx, active.Project.ID, func(e reqlog.Entry) error {
		if !replayable(e) {
			return nil
		}

		if expr != nil {
			ok, err := filter.Match(expr, Subject(e))
			if err != nil || !ok {
				return err
			}
		}

		fn(rules.Recorded{
			ID: e.ID, Method: e.Method, URL: e.URL,
			ContentType: e.Headers.Get("Content-Type"), Body: e.Body,
		})

		return nil
	})
}

// replayable says an entry holds a whole response that means the same to
// another client. A 304 speaks of a copy only the first one had, and what
// a replay answered is not a recording of anything.
func replayable(e reqlog.Entry) bool {
	res := e.Response

	return res != nil && !res.BodyTruncated && !res.BodyStreamed &&
		e.Tunnel == nil && e.WebSocket == nil &&
		res.StatusCode >= http.StatusOK && res.StatusCode != http.StatusNotModified &&
		!slices.ContainsFunc(e.Rules, func(r reqlog.AppliedRule) bool {
			return r.Action == string(projectmodels.ActionReplay)
		})
}

// Recording implements rules.Library.
func (s *Service) Recording(ctx context.Context, id string) (*http.Response, error) {
	e, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}

	if e.Response == nil {
		return nil, ErrNotFound
	}

	h := e.Response.Headers.ToHTTP()

	// The body was stored decoded and whole, whatever it was framed as.
	for _, name := range []string{"Content-Length", "Content-Encoding", "Transfer-Encoding", "Connection", "Keep-Alive"} {
		h.Del(name)
	}

	return &http.Response{
		StatusCode:    e.Response.StatusCode,
		Status:        fmt.Sprintf("%d %s", e.Response.StatusCode, e.Response.Status),
		Header:        h,
		Body:          httpmsg.Replace(e.Response.Body),
		ContentLength: int64(len(e.Response.Body)),
	}, nil
}

var _ rules.Library = (*Service)(nil)
