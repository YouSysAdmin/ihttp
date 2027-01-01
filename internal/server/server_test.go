package server_test

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yousysadmin/ihttp/internal/server"
	"github.com/yousysadmin/ihttp/internal/testutil"
)

// An open console holds an event stream, and a stream never ends by
// itself, so the exit would otherwise sit out its whole timeout.
func TestShutdownEndsTheEventStreams(t *testing.T) {
	stack := testutil.New(t)
	srv := server.New("", server.Deps{Projects: stack.Projects, Bus: stack.Bus, Rules: stack.Rules})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	go func() { _ = srv.Serve(ln) }()

	res, err := http.Get("http://" + ln.Addr().String() + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown with a stream open: %v", err)
	}
}

// Another site's page can post a plain form here without asking. Nothing
// but a browser sends these headers, so a script is not affected.
func TestAnotherSitesPageCannotChangeAnything(t *testing.T) {
	stack := testutil.New(t)
	stack.OpenProject(t, "open")

	for _, c := range []struct {
		name, origin, site string
		want               int
	}{
		{"another site", "https://evil.test", "cross-site", http.StatusForbidden},
		{"another site, old browser", "https://evil.test", "", http.StatusForbidden},
		{"the console", stack.Console.URL, "same-origin", http.StatusNoContent},
		{"a script", "", "", http.StatusNoContent},
	} {
		req, err := http.NewRequest(http.MethodPost, stack.Console.URL+"/api/projects/close", strings.NewReader(""))
		if err != nil {
			t.Fatal(err)
		}

		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}

		if c.site != "" {
			req.Header.Set("Sec-Fetch-Site", c.site)
		}

		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}

		_ = res.Body.Close()

		if res.StatusCode != c.want {
			t.Errorf("%s: %d, want %d", c.name, res.StatusCode, c.want)
		}
	}
}
