package proxy_test

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yousysadmin/ihttp/internal/core/httpmsg"
	"github.com/yousysadmin/ihttp/internal/core/wsframe"
	"github.com/yousysadmin/ihttp/internal/domain/intercept"
	"github.com/yousysadmin/ihttp/internal/models/project"
	"github.com/yousysadmin/ihttp/internal/proxy"
	"github.com/yousysadmin/ihttp/internal/testutil"
)

// wsStack is an open project, a connection to an echoing server through
// the proxy, and the id of its log entry.
func wsStack(t *testing.T, change func(*project.Settings)) (*testutil.Stack, net.Conn, *bufio.Reader, string) {
	t.Helper()

	stack := testutil.New(t)
	stack.OpenProject(t, "ws")

	if change != nil {
		settings(t, stack, change)
	}

	conn, br := wsClient(t, stack, echoUpstream(t, new(atomic.Bool)))

	list, _, err := stack.ReqLogs.List(t.Context(), reqlogList())
	if err != nil || len(list) != 1 {
		t.Fatalf("the handshake is not in the log: %v, %v", list, err)
	}

	return stack, conn, br, list[0].ID
}

func settings(t *testing.T, stack *testutil.Stack, change func(*project.Settings)) {
	t.Helper()

	if _, err := stack.Projects.UpdateSettings(t.Context(), func(s *project.Settings) error {
		change(s)

		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func text(t *testing.T, conn net.Conn, s string) {
	t.Helper()
	send(t, conn, wsframe.Header{Fin: true, Opcode: wsframe.Text}, []byte(s))
}

func expect(t *testing.T, br *bufio.Reader, want string) {
	t.Helper()

	if _, got := recv(t, br); string(got) != want {
		t.Fatalf("the client got %q, want %q", got, want)
	}
}

// recorded waits until the log holds n messages, and lists them as
// direction, payload and what was done.
func recorded(t *testing.T, stack *testutil.Stack, id string, n int) []string {
	t.Helper()

	var out []string

	testutil.Eventually(t, 3*time.Second, func() bool {
		list, _, err := stack.ReqLogs.Messages(t.Context(), id, 0, 0)
		if err != nil {
			t.Fatal(err)
		}

		out = nil

		for _, m := range list {
			line := m.Direction + " " + m.Preview

			for mark, on := range map[string]bool{"edited": m.Edited, "dropped": m.Dropped, "injected": m.Injected} {
				if on {
					line += " " + mark
				}
			}

			out = append(out, line)
		}

		return len(out) == n
	}, fmt.Sprintf("%d messages", n))

	return out
}

func TestWebSocketRules(t *testing.T) {
	rule := func(name, filter string, a project.RuleAction) project.Rule {
		return project.Rule{Enabled: true, Name: name, URL: "/socket$", Filter: filter, Action: a}
	}

	stack, conn, br, id := wsStack(t, func(s *project.Settings) {
		s.Rules = []project.Rule{
			rule("other connection", "req.path = /elsewhere", project.RuleAction{Type: project.ActionWSDrop}),
			rule("drop typing", "req.websocket = true", project.RuleAction{
				Type: project.ActionWSDrop, Direction: "out", Pattern: `"typing"`,
			}),
			rule("price", "", project.RuleAction{
				Type: project.ActionWSReplace, Direction: "in", Pattern: `"price":\d+`, Replace: `"price":0`,
			}),
		}
	})

	text(t, conn, `"typing"`)
	text(t, conn, `plain`)
	expect(t, br, `plain`)
	text(t, conn, `{"price":12}`)
	expect(t, br, `{"price":0}`)

	// A message in fragments with a ping between them reaches the rule
	// whole, and the ping does not wait for it.
	send(t, conn, wsframe.Header{Opcode: wsframe.Text}, []byte(`{"pri`))
	send(t, conn, wsframe.Header{Fin: true, Opcode: wsframe.Ping}, []byte("p"))

	if op, _ := recv(t, br); op != wsframe.Pong {
		t.Fatalf("got %s between the fragments, want the pong", op)
	}

	send(t, conn, wsframe.Header{Fin: true, Opcode: wsframe.Continuation}, []byte(`ce":7}`))
	expect(t, br, `{"price":0}`)

	want := []string{
		`out "typing" dropped`, `out plain`, `in plain`, `out {"price":12}`, `in {"price":0} edited`,
		`out p`, `in p`, `out {"price":7}`, `in {"price":0} edited`,
	}
	if got := recorded(t, stack, id, len(want)); !slices.Equal(got, want) {
		t.Errorf("recorded\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	if s := stack.Rules.Stats(); s[0].Fired != 0 || s[1].Fired != 1 || s[2].Fired != 2 {
		t.Errorf("stats %+v", s)
	}

	// The connection stands, and a rule changed now is the one in force.
	settings(t, stack, func(s *project.Settings) { s.Rules = nil })
	text(t, conn, `{"price":5}`)
	expect(t, br, `{"price":5}`)
}

// A delay is a late message and not a slower connection: three sent at
// once arrive together, in order, and a close does not overtake them.
func TestWebSocketDelayKeepsOrder(t *testing.T) {
	const delay = 400 * time.Millisecond

	_, conn, br, _ := wsStack(t, func(s *project.Settings) {
		s.Rules = []project.Rule{{Enabled: true, Action: project.RuleAction{
			Type: project.ActionWSDelay, Direction: "out", DelayMS: int(delay.Milliseconds()),
		}}}
	})

	started := time.Now()

	for _, s := range []string{"a", "b", "c"} {
		text(t, conn, s)
	}

	send(t, conn, wsframe.Header{Fin: true, Opcode: wsframe.Close}, []byte{0x03, 0xe8})

	for _, s := range []string{"a", "b", "c"} {
		expect(t, br, s)
	}

	if took := time.Since(started); took < delay || took > 2*delay+delay/2 {
		t.Errorf("three messages took %s, want one delay of %s", took, delay)
	}

	if op, _ := recv(t, br); op != wsframe.Close {
		t.Errorf("got %s, want the close", op)
	}
}

func TestWebSocketMessageTooLargeForARulePasses(t *testing.T) {
	_, conn, br, _ := wsStack(t, func(s *project.Settings) {
		s.Rules = []project.Rule{{Enabled: true, Action: project.RuleAction{
			Type: project.ActionWSReplace, Direction: "out", Pattern: "^small", Replace: "edited",
		}}}
	})

	// Over the limit in the second fragment, so the first was gathered.
	first, second := bytes.Repeat([]byte("x"), 600<<10), bytes.Repeat([]byte("y"), 600<<10)

	text(t, conn, "small one")
	send(t, conn, wsframe.Header{Opcode: wsframe.Binary}, first)
	send(t, conn, wsframe.Header{Fin: true, Opcode: wsframe.Continuation}, second)
	text(t, conn, "small two")

	expect(t, br, "edited one")

	if op, got := recv(t, br); op != wsframe.Binary || !bytes.Equal(got, append(first, second...)) {
		t.Errorf("the large message came back as %s, %d bytes", op, len(got))
	}

	expect(t, br, "edited two")
}

func TestWebSocketMessagesAreHeld(t *testing.T) {
	stack, conn, br, id := wsStack(t, func(s *project.Settings) {
		s.Intercept = project.InterceptSettings{MessagesEnabled: true, MessageFilter: `ws.direction = out AND NOT skip`}
	})

	held := func() intercept.Item {
		t.Helper()

		var it intercept.Item

		testutil.Eventually(t, 3*time.Second, func() bool {
			items := stack.Intercept.Items()
			if len(items) == 1 {
				it = items[0]
			}

			return len(items) == 1
		}, "a held message")

		return it
	}

	text(t, conn, "one")
	text(t, conn, "two")

	it := held()
	if it.Kind != intercept.KindMessage || it.EntryID != id || string(it.Message.Payload) != "one" ||
		it.Message.Direction != "out" || !strings.HasSuffix(it.Request.URL, "/socket") {
		t.Fatalf("held %+v, %+v", it, it.Message)
	}

	// A ping is answered while the message waits, or the peer hangs up.
	send(t, conn, wsframe.Header{Fin: true, Opcode: wsframe.Ping}, nil)

	if op, _ := recv(t, br); op != wsframe.Pong {
		t.Fatalf("got %s, want the pong", op)
	}

	if err := stack.Intercept.ForwardMessage(it.ID, &intercept.ForwardMessage{Payload: httpmsg.Body("uno")}); err != nil {
		t.Fatal(err)
	}

	expect(t, br, "uno")

	testutil.Eventually(t, 3*time.Second, func() bool {
		items := stack.Intercept.Items()

		return len(items) == 1 && string(items[0].Message.Payload) == "two"
	}, "the second message")

	if err := stack.Intercept.DropMessage(held().ID); err != nil {
		t.Fatal(err)
	}

	text(t, conn, "skip this one")
	expect(t, br, "skip this one")

	// Switching it off lets go of what waits.
	text(t, conn, "three")
	held()
	settings(t, stack, func(s *project.Settings) { s.Intercept.MessagesEnabled = false })
	expect(t, br, "three")

	want := []string{
		"out ", "in ", "out uno edited", "in uno", "out two dropped", "out skip this one", "in skip this one", "out three", "in three",
	}
	if got := recorded(t, stack, id, len(want)); !slices.Equal(got, want) {
		t.Errorf("recorded\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A held message does not outlive its connection.
func TestHeldWebSocketMessageGoesWithTheConnection(t *testing.T) {
	stack, conn, _, _ := wsStack(t, func(s *project.Settings) {
		s.Intercept = project.InterceptSettings{MessagesEnabled: true}
	})

	text(t, conn, "waiting")
	testutil.Eventually(t, 3*time.Second, func() bool { return len(stack.Intercept.Items()) == 1 }, "a held message")

	_ = conn.Close()

	testutil.Eventually(t, 5*time.Second, func() bool { return len(stack.Intercept.Items()) == 0 }, "an empty queue")
}

func TestWebSocketInjection(t *testing.T) {
	stack, conn, br, id := wsStack(t, nil)

	post := func(id, body string) int {
		t.Helper()

		res, err := http.Post(stack.Console.URL+"/api/request-logs/"+id+"/messages", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}

		_ = res.Body.Close()

		return res.StatusCode
	}

	// To the server, which echoes it, and then to the client alone.
	if got := post(id, `{"direction":"out","payload":"from me"}`); got != http.StatusNoContent {
		t.Fatalf("out answered %d", got)
	}

	expect(t, br, "from me")

	if got := post(id, `{"direction":"in","payload":"AAEC","base64":true}`); got != http.StatusNoContent {
		t.Fatalf("in answered %d", got)
	}

	if op, got := recv(t, br); op != wsframe.Binary || !bytes.Equal(got, []byte{0, 1, 2}) {
		t.Errorf("the client got %s %v", op, got)
	}

	want := []string{"out from me injected", "in from me", "in  injected"}
	if got := recorded(t, stack, id, 3); !slices.Equal(got, want) {
		t.Errorf("recorded %q, want %q", got, want)
	}

	for body, want := range map[string]int{
		`{"direction":"up","payload":"x"}`:                http.StatusBadRequest,
		`{"direction":"out","payload":"!","base64":true}`: http.StatusBadRequest,
	} {
		if got := post(id, body); got != want {
			t.Errorf("%s answered %d, want %d", body, got, want)
		}
	}

	if got := post("nope", `{"direction":"out","payload":"x"}`); got != http.StatusConflict {
		t.Errorf("an unknown connection answered %d", got)
	}

	_ = conn.Close()

	testutil.Eventually(t, 3*time.Second, func() bool {
		return post(id, `{"direction":"out","payload":"x"}`) == http.StatusConflict
	}, "a closed connection to refuse")
}

var _ proxy.WebSocketEditor = (*intercept.Service)(nil)
