package mcp_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yousysadmin/ihttp/internal/domain/reqlog"
	"github.com/yousysadmin/ihttp/internal/mcp"
	"github.com/yousysadmin/ihttp/internal/testutil"
)

// call runs one tool against a real console and returns its text.
func call(t *testing.T, stack *testutil.Stack, name string, args any) string {
	t.Helper()

	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}

	for _, tool := range mcp.Tools(mcp.NewClient(stack.Console.URL), mcp.Options{AllowWrite: true}) {
		if tool.Name != name {
			continue
		}

		out, err := tool.Call(t.Context(), jsontext.Value(raw))
		if err != nil {
			return "error: " + err.Error()
		}

		return out
	}

	t.Fatalf("no tool %s", name)

	return ""
}

func TestRulesAreAddedAndSwitched(t *testing.T) {
	stack := testutil.New(t)
	stack.OpenProject(t, "mcp")

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "real") }))
	defer target.Close()

	status := func() int {
		res, err := stack.Client().Get(target.URL + "/pay")
		if err != nil {
			t.Fatal(err)
		}

		_ = res.Body.Close()

		return res.StatusCode
	}

	out := call(t, stack, "rule_add", map[string]any{
		"name": "fail twice", "url": "/pay$", "times": 2,
		"action": map[string]any{"type": "block", "status": 503},
	})
	if !strings.Contains(out, "on ") || !strings.Contains(out, "(2 times at most)") {
		t.Fatalf("rule_add answered %q", out)
	}

	if a, b, c := status(), status(), status(); a != 503 || b != 503 || c != 200 {
		t.Errorf("got %d %d %d, want 503 503 200", a, b, c)
	}

	id := stack.Projects.Active().Project.Settings.Rules[0].ID

	if out := call(t, stack, "rules_list", struct{}{}); !strings.Contains(out, id) || !strings.Contains(out, "acted 2 times") {
		t.Errorf("rules_list answered %q", out)
	}

	if out := call(t, stack, "rule_switch", map[string]any{"id": id, "enabled": false}); !strings.Contains(out, "off") {
		t.Errorf("rule_switch answered %q", out)
	}

	if got := status(); got != 200 {
		t.Errorf("the rule still acts: %d", got)
	}

	for name, args := range map[string]any{
		"rule_switch": map[string]any{"id": "nope", "enabled": true},
		"rule_add":    map[string]any{"name": "x", "action": map[string]any{"type": "mock", "status": 9}},
	} {
		if out := call(t, stack, name, args); !strings.HasPrefix(out, "error: ") {
			t.Errorf("%s accepted %v: %q", name, args, out)
		}
	}
}

func TestSendWithOtherHeaders(t *testing.T) {
	stack := testutil.New(t)
	stack.OpenProject(t, "mcp")

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "a=%s b=%s c=%s", r.Header.Get("X-A"), r.Header.Get("X-B"), r.Header.Get("X-C"))
	}))
	defer target.Close()

	req, _ := http.NewRequest(http.MethodGet, target.URL, nil)
	for _, name := range []string{"X-A", "X-B", "X-C"} {
		req.Header.Set(name, "old")
	}

	res, err := stack.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	_ = res.Body.Close()

	var id string

	testutil.Eventually(t, 3*time.Second, func() bool {
		list, _, _ := stack.ReqLogs.List(t.Context(), reqlog.ListParams{})
		if len(list) == 1 {
			id = list[0].ID
		}

		return id != ""
	}, "the exchange in the log")

	out := call(t, stack, "sender_send", map[string]any{
		"from_log_id": id, "headers": map[string]string{"x-a": "new"}, "remove_headers": []string{"x-b"},
	})
	if !strings.Contains(out, "a=new b= c=old") {
		t.Errorf("the server saw other headers: %s", out)
	}
}
