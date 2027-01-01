package filter

import (
	"net/url"
	"testing"
)

func TestQuotesAreEscapedWithABackslash(t *testing.T) {
	cases := map[string]string{
		`"plain"`:                   `plain`,
		`"a \"quoted\" word"`:       `a "quoted" word`,
		`"\""`:                      `"`,
		`"api\.example\.com"`:       `api\.example\.com`,
		`"\\"`:                      `\\`,
		`"\\\""`:                    `\\"`,
		`"{\"status\":\"failed\"}"`: `{"status":"failed"}`,
		`"кирилиця \"так\""`:        `кирилиця "так"`,
	}

	for query, want := range cases {
		e, err := Parse(query)
		if err != nil {
			t.Errorf("Parse(%s): %v", query, err)

			continue
		}

		if text, ok := e.(Text); !ok || text.Value != want {
			t.Errorf("Parse(%s) = %v, want %s", query, e, want)
		}
	}

	// What follows the closing quote is still read from the right place.
	e, err := Parse(`req.body contains "say \"hi\"" AND req.method = POST`)
	if err != nil || len(Keys(e)) != 2 {
		t.Errorf("two terms came out as %v, %v", e, err)
	}

	for _, query := range []string{`"open`, `"open \"`, `"`} {
		if e, err := Parse(query); err == nil {
			t.Errorf("Parse(%s) = %v, want an unclosed quote", query, e)
		}
	}
}

func TestMessageSubject(t *testing.T) {
	u, _ := url.Parse("https://chat.example.com/socket")
	s := MessageSubject{
		HTTPSubject: NewHTTPSubject(Request{Method: "GET", URL: u}, nil),
		Msg:         Message{Direction: "out", Opcode: "text", Payload: []byte(`{"type":"ping"}`)},
	}

	cases := map[string]bool{
		`ws.direction = out`:                   true,
		`ws.direction = in`:                    false,
		`ws.payload contains ping`:             true,
		`ws.size > 10 AND ws.opcode = text`:    true,
		`req.host = chat.example.com AND ping`: true,
		`req.header.authorization exists`:      false,
	}

	for q, want := range cases {
		if got, err := Match(mustParse(t, q), s); err != nil || got != want {
			t.Errorf("Match(%q) = %v, %v, want %v", q, got, err, want)
		}
	}

	// A key only a finished exchange has, and the other way round: a log
	// query cannot name the payload.
	for _, q := range []string{`res.statusCode = 200`, `ws.messages > 1`} {
		if Validate(mustParse(t, q), MessageSubject{}) == nil {
			t.Errorf("%s was accepted over a message", q)
		}
	}

	if Validate(mustParse(t, `ws.payload contains x`), HTTPSubject{}) == nil {
		t.Error("ws.payload was accepted over the log")
	}
}
