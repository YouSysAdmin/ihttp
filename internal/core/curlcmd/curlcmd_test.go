package curlcmd_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/yousysadmin/ihttp/internal/core/curlcmd"
	"github.com/yousysadmin/ihttp/internal/core/httpmsg"
)

func TestParse(t *testing.T) {
	cases := map[string]struct {
		in      string
		method  string
		url     string
		headers []string
		body    string
		ignored []string
	}{
		"bare": {in: `curl example.com/x`, method: "GET", url: "http://example.com/x"},
		"browser, posix": {
			in: "curl 'https://api.example.com/v1/login?a=1' \\\n  -H 'accept: */*' \\\n  -H 'content-type: application/json' \\\n" +
				`  --data-raw $'{"name":"it\'s \u0041da","note":"a\\nb"}' \` + "\n  --compressed",
			method: "POST", url: "https://api.example.com/v1/login?a=1",
			headers: []string{"accept: */*", "content-type: application/json"},
			body:    `{"name":"it's Ada","note":"a\nb"}`,
			ignored: []string{"--compressed"},
		},
		"browser, windows": {
			in: "curl ^\"https://api.example.com/x?a=1^&b=2^\" ^\r\n  -H ^\"accept: */*^\" ^\r\n" +
				`  --data-raw ^"^{^\^"ok^\^":true^}^"`,
			method: "POST", url: "https://api.example.com/x?a=1&b=2",
			headers: []string{"accept: */*", "Content-Type: application/x-www-form-urlencoded"},
			body:    `{"ok":true}`,
		},
		"letters run together": {
			in:     `curl -sSLkXPUT -d'a=1' -d b=2 https://x.test/`,
			method: "PUT", url: "https://x.test/", body: "a=1&b=2",
			headers: []string{"Content-Type: application/x-www-form-urlencoded"},
			ignored: []string{"--location", "--insecure"},
		},
		"json": {
			in: `curl --json '{"a":1}' https://x.test/`, method: "POST", url: "https://x.test/", body: `{"a":1}`,
			headers: []string{"Content-Type: application/json", "Accept: application/json"},
		},
		"get with data": {
			in: `curl -G https://x.test/s?q=1 --data-urlencode 'name=a b'`, method: "GET", url: "https://x.test/s?q=1&name=a+b",
		},
		"user and agent": {
			in: `curl -u me:secret -A agent/1 https://x.test/`, method: "GET", url: "https://x.test/",
			headers: []string{"Authorization: Basic bWU6c2VjcmV0", "User-Agent: agent/1"},
		},
		"values of other options are not the URL": {
			in: `curl -o out.json --max-time 5 -x http://127.0.0.1:6080 https://x.test/`, method: "GET", url: "https://x.test/",
			ignored: []string{"--max-time", "--proxy"},
		},
		"head": {in: `$ curl -I https://x.test/`, method: "HEAD", url: "https://x.test/"},
		"empty body": {
			in: `curl -X POST -d '' https://x.test/`, method: "POST", url: "https://x.test/",
			headers: []string{"Content-Type: application/x-www-form-urlencoded"},
		},
		"a name to fill in": {in: `curl "${base}/users"`, method: "GET", url: "${base}/users"},
	}

	for name, want := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := curlcmd.Parse(want.in)
			if err != nil {
				t.Fatal(err)
			}

			if got.Method != want.method || got.URL != want.url || string(got.Body) != want.body {
				t.Errorf("got %s %s %q, want %s %s %q", got.Method, got.URL, got.Body, want.method, want.url, want.body)
			}

			var headers []string
			for _, h := range got.Headers {
				headers = append(headers, h.Name+": "+h.Value)
			}

			if !slices.Equal(headers, want.headers) {
				t.Errorf("headers %q, want %q", headers, want.headers)
			}

			if !slices.Equal(got.Ignored, want.ignored) {
				t.Errorf("ignored %q, want %q", got.Ignored, want.ignored)
			}
		})
	}
}

func TestParseForm(t *testing.T) {
	got, err := curlcmd.Parse(`curl -F name=Ada -F "note=two words" https://x.test/`)
	if err != nil {
		t.Fatal(err)
	}

	_, boundary, ok := strings.Cut(got.Headers.Get("Content-Type"), "boundary=")
	if !ok || strings.Count(string(got.Body), "--"+boundary) != 3 || !strings.Contains(string(got.Body), "\r\n\r\ntwo words\r\n") {
		t.Errorf("form came out as %q with %q", got.Body, got.Headers)
	}
}

func TestParseRefuses(t *testing.T) {
	for in, want := range map[string]string{
		``:                                    "not a curl command",
		`wget https://x.test/`:                "not a curl command",
		`curl`:                                "no URL",
		`curl -d @body.json https://x.test/`:  "body.json",
		`curl -F f=@pic.png https://x.test/`:  "pic.png",
		`curl 'https://x.test/`:               "not closed",
		`curl --nonsense https://x.test/`:     "--nonsense",
		`curl https://a.test/ https://b.test`: "2 URLs",
		`curl https://a.test/ -H`:             "needs a value",
	} {
		if _, err := curlcmd.Parse(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%s) answered %v, want something about %q", in, err, want)
		}
	}
}

// What this program writes as curl it has to read back.
func TestParseReadsOurOwnSnippet(t *testing.T) {
	in := httpmsg.SnippetInput{
		Method: "PATCH", URL: "https://api.example.com/v1/x?ids[]=1&q=a%20b", Proto: "HTTP/1.1",
		Headers: httpmsg.Headers{{Name: "Content-Type", Value: "application/json"}, {Name: "X-Quote", Value: `it's "so"`}},
		Body:    httpmsg.Body("{\"a\": \"it's\"}\n"),
	}

	got, err := curlcmd.Parse(httpmsg.Curl(in))
	if err != nil {
		t.Fatalf("%v in %s", err, httpmsg.Curl(in))
	}

	if got.Method != in.Method || got.URL != in.URL || string(got.Body) != string(in.Body) ||
		got.Headers.Get("X-Quote") != `it's "so"` {
		t.Errorf("read back %+v from %s", got, httpmsg.Curl(in))
	}
}
