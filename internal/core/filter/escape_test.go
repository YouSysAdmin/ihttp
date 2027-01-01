package filter

import "testing"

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
