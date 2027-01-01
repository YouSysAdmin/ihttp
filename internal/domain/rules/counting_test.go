package rules_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yousysadmin/ihttp/internal/domain/reqlog"
	"github.com/yousysadmin/ihttp/internal/domain/rules"
	"github.com/yousysadmin/ihttp/internal/models/project"
	"github.com/yousysadmin/ihttp/internal/testutil"
)

func upstream(t *testing.T, body string) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)

	return srv
}

func TestRuleActsOnSomeOfTheMatches(t *testing.T) {
	cases := map[string]struct {
		every, times int
		want         []int
	}{
		"always":          {0, 0, []int{503, 503, 503, 503, 503, 503}},
		"first two":       {0, 2, []int{503, 503, 200, 200, 200, 200}},
		"every third":     {3, 0, []int{200, 200, 503, 200, 200, 503}},
		"only the second": {2, 1, []int{200, 503, 200, 200, 200, 200}},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			stack := testutil.New(t)
			stack.OpenProject(t, "counting")
			target := upstream(t, "real")

			setRules(t, stack, project.Rule{
				Name: "fail", URL: "/retry", Every: c.every, Times: c.times,
				Action: project.RuleAction{Type: project.ActionBlock, Status: 503},
			})

			var got []int

			for range c.want {
				res, _ := get(t, stack, target.URL+"/retry", nil)
				got = append(got, res.StatusCode)
			}

			if !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}

			stats := stack.Rules.Stats()
			if len(stats) != 1 || stats[0].Matched != 6 || stats[0].LastAt.IsZero() {
				t.Errorf("stats %+v", stats)
			}
		})
	}
}

// Editing a rule or switching it on starts it over, and a change to
// another rule or setting leaves both its count and the captured values.
func TestCountsStartOverWithTheRule(t *testing.T) {
	stack := testutil.New(t)
	stack.OpenProject(t, "rearm")
	target := upstream(t, "token=abc")

	setRules(t, stack,
		project.Rule{Name: "fail once", URL: "/x", Times: 1, Action: project.RuleAction{Type: project.ActionBlock}},
		project.Rule{Name: "token", URL: "/login", Action: project.RuleAction{
			Type: project.ActionCapture, From: "res.body", Pattern: "token=(.*)", Name: "token",
		}},
	)

	status := func() int {
		res, _ := get(t, stack, target.URL+"/x", nil)

		return res.StatusCode
	}

	get(t, stack, target.URL+"/login", nil)

	if a, b := status(), status(); a != 502 || b != 200 {
		t.Fatalf("got %d then %d, want 502 then 200", a, b)
	}

	id := stack.Projects.Active().Project.Settings.Rules[0].ID

	if _, err := stack.Projects.AddRule(t.Context(), project.Rule{
		Enabled: true, Name: "other", URL: "/other", Action: project.RuleAction{Type: project.ActionBlock},
	}); err != nil {
		t.Fatal(err)
	}

	if got := status(); got != 200 {
		t.Errorf("adding another rule started this one over: %d", got)
	}

	if len(stack.Rules.Variables()) != 1 {
		t.Error("adding a rule forgot the captured values")
	}

	for _, on := range []bool{false, true} {
		if _, err := stack.Projects.SwitchRule(t.Context(), id, on); err != nil {
			t.Fatal(err)
		}
	}

	if got := status(); got != 502 {
		t.Errorf("switching the rule off and on did not start it over: %d", got)
	}

	stack.OpenProject(t, "another")

	if len(stack.Rules.Variables()) != 0 {
		t.Error("another project sees the captured values")
	}
}

func TestEntryNamesTheRulesThatApplied(t *testing.T) {
	stack := testutil.New(t)
	stack.OpenProject(t, "applied")
	target := upstream(t, "real")

	setRules(t, stack,
		project.Rule{Name: "users", URL: "/users", Action: project.RuleAction{Type: project.ActionMock, Body: "fake"}},
		project.Rule{Name: "mark", URL: "/users", Action: project.RuleAction{
			Type: project.ActionSetRequestHeader, Headers: []project.Header{{Name: "X-A", Value: "1"}},
		}},
	)

	get(t, stack, target.URL+"/users", nil)
	get(t, stack, target.URL+"/plain", nil)

	search := func(q string) []string {
		list, _, err := stack.ReqLogs.List(t.Context(), reqlog.ListParams{Search: q})
		if err != nil {
			t.Fatal(err)
		}

		var out []string

		for _, s := range list {
			out = append(out, fmt.Sprintf("%s %d", s.URL[strings.LastIndex(s.URL, "/"):], s.Rules))
		}

		return out
	}

	for q, want := range map[string][]string{
		"req.rule = mock":     {"/users 2"},
		"req.rule = Mark":     {"/users 2"},
		"NOT req.rule exists": {"/plain 0"},
	} {
		if got := search(q); !slices.Equal(got, want) {
			t.Errorf("%s found %v, want %v", q, got, want)
		}
	}
}

// waitLogged waits until n answered exchanges are in the log, since a
// response is stored after the client has it.
func waitLogged(t *testing.T, stack *testutil.Stack, n int) {
	t.Helper()

	testutil.Eventually(t, 3*time.Second, func() bool {
		found := 0
		err := stack.ReqLogs.Recordings(t.Context(), "", func(rules.Recorded) { found++ })

		return err == nil && found == n
	}, fmt.Sprintf("%d recordings", n))
}

func TestReplayAnswersFromTheLog(t *testing.T) {
	stack := testutil.New(t)
	stack.OpenProject(t, "replay")

	var calls atomic.Int64

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Recorded", "yes")
		w.WriteHeader(http.StatusAccepted)
		_, _ = fmt.Fprintf(w, "%d %s %s", calls.Add(1), r.URL.Path, body)
	}))
	defer target.Close()

	post := func(path, body string) (int, string) {
		t.Helper()

		res, err := stack.Client().Post(target.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()

		out, _ := io.ReadAll(res.Body)

		return res.StatusCode, string(out)
	}

	// The recording: one path asked twice, and two GraphQL operations
	// that share a URL.
	get(t, stack, target.URL+"/status", nil)
	get(t, stack, target.URL+"/status", nil)
	post("/graphql", `{"query":"query Me { me { id } }"}`)
	post("/graphql", `{"query":"query Team { team { id } }"}`)
	waitLogged(t, stack, 4)

	setRules(t, stack, project.Rule{Name: "scenario", Action: project.RuleAction{
		Type: project.ActionReplay, Query: "res.statusCode = 202",
	}})

	expect := func(got, want string) {
		t.Helper()

		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}

	// In order, and the last one from then on.
	for _, want := range []string{"1 /status ", "2 /status ", "2 /status "} {
		res, body := get(t, stack, target.URL+"/status", nil)
		expect(body, want)

		if res.StatusCode != http.StatusAccepted || res.Header.Get("X-Recorded") != "yes" {
			t.Errorf("answered %d %v", res.StatusCode, res.Header)
		}
	}

	// By operation, with variables the recording never saw.
	_, body := post("/graphql", `{"query":"query Team { team { id } }","variables":{"a":1}}`)
	expect(body, `4 /graphql {"query":"query Team { team { id } }"}`)

	if n := calls.Load(); n != 4 {
		t.Errorf("the backend was called %d times, want the 4 recorded", n)
	}

	// Nothing recorded: on to the backend, or refused when strict.
	_, body = get(t, stack, target.URL+"/new", nil)
	expect(body, "5 /new ")

	testutil.Eventually(t, 3*time.Second, func() bool {
		list, _, err := stack.ReqLogs.List(t.Context(), reqlog.ListParams{Search: "req.rule = replay AND req.path = /status"})

		return err == nil && len(list) == 3
	}, "the replayed answers in the log")

	setRules(t, stack, project.Rule{Name: "scenario", Action: project.RuleAction{
		Type: project.ActionReplay, Query: "req.path = /status", Strict: true,
	}})

	res, body := get(t, stack, target.URL+"/new", nil)
	if res.StatusCode != http.StatusBadGateway || !strings.Contains(body, "nothing recorded for GET") {
		t.Errorf("strict answered %d %q", res.StatusCode, body)
	}

	// What the first rule answered is in the log under the same path and
	// is not a recording, so the sequence is the real one.
	for _, want := range []string{"1 /status ", "2 /status ", "2 /status "} {
		_, body = get(t, stack, target.URL+"/status", nil)
		expect(body, want)
	}
}

func TestNewRulesAreChecked(t *testing.T) {
	for name, r := range map[string]project.Rule{
		"negative count":     {Every: -1, Action: project.RuleAction{Type: project.ActionBlock}},
		"rule about rules":   {Filter: "req.rule = x", Action: project.RuleAction{Type: project.ActionBlock}},
		"replay query":       {Action: project.RuleAction{Type: project.ActionReplay, Query: "req.nope = 1"}},
		"broken query":       {Action: project.RuleAction{Type: project.ActionReplay, Query: "(req.method"}},
		"direction":          {Action: project.RuleAction{Type: project.ActionWSDrop, Direction: "up"}},
		"message pattern":    {Action: project.RuleAction{Type: project.ActionWSDrop, Pattern: "("}},
		"nothing to replace": {Action: project.RuleAction{Type: project.ActionWSReplace}},
		"no delay":           {Action: project.RuleAction{Type: project.ActionWSDelay}},
	} {
		if _, err := rules.Compile([]project.Rule{r}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	if _, err := rules.Compile([]project.Rule{{Action: project.RuleAction{Type: project.ActionReplay}}}); err != nil {
		t.Errorf("a replay of the whole log was refused: %v", err)
	}
}
