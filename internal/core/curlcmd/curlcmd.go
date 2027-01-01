// Package curlcmd reads a curl command line into the request it would
// make: what "Copy as cURL" of a browser gives, in its POSIX and its
// Windows form, and what people write in documentation.
package curlcmd

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yousysadmin/ihttp/internal/core/httpmsg"
)

// Command is the request a command line describes.
type Command struct {
	Method  string
	URL     string
	Proto   string
	Headers httpmsg.Headers
	Body    httpmsg.Body

	// Ignored names the options that were understood and have no place in
	// a request, for a reader to know what was lost: --insecure, --proxy.
	Ignored []string
}

// ErrNotCurl is text that does not start with curl.
var ErrNotCurl = errors.New("this is not a curl command")

// takesValue lists the options without a place in a request that are
// followed by a value, which must not be taken for the URL. The quiet
// ones say how curl prints and are not worth mentioning.
var (
	takesValue = []string{
		"--max-time", "--connect-timeout", "--proxy", "--proxy-user", "--noproxy", "--cacert", "--capath", "--cert",
		"--key", "--pass", "--cert-type", "--key-type", "--resolve", "--connect-to", "--retry", "--retry-delay",
		"--retry-max-time", "--max-redirs", "--interface", "--limit-rate", "--ciphers", "--tls-max", "--unix-socket",
		"--cookie-jar", "--config", "--dns-servers", "--socks5", "--socks5-hostname",
	}
	takesValueQuietly = []string{"--output", "--write-out", "--dump-header", "--stderr", "--trace", "--trace-ascii"}
	flags             = []string{
		"--insecure", "--location", "--location-trusted", "--compressed", "--ipv4", "--ipv6", "--globoff",
		"--tlsv1", "--tlsv1.0", "--tlsv1.1", "--tlsv1.2", "--tlsv1.3", "--path-as-is", "--digest", "--ntlm", "--negotiate",
		"--netrc", "--tcp-nodelay", "--no-keepalive", "--http3", "--http2-prior-knowledge",
	}
	quiet = []string{
		"--silent", "--show-error", "--verbose", "--include", "--fail", "--fail-with-body", "--progress-bar",
		"--no-buffer", "--remote-name", "--remote-header-name", "--basic", "--no-progress-meter",
	}
)

// short is what the one-letter options stand for.
var short = map[byte]string{
	'X': "--request", 'H': "--header", 'd': "--data", 'F': "--form", 'u': "--user", 'A': "--user-agent",
	'e': "--referer", 'b': "--cookie", 'G': "--get", 'I': "--head", 'r': "--range",
	'k': "--insecure", 'L': "--location", 's': "--silent", 'S': "--show-error", 'v': "--verbose", 'i': "--include",
	'f': "--fail", 'N': "--no-buffer", 'O': "--remote-name", 'J': "--remote-header-name", 'g': "--globoff",
	'4': "--ipv4", '6': "--ipv6", '1': "--tlsv1", '0': "--http1.0", 'n': "--netrc", '#': "--progress-bar",
	'o': "--output", 'w': "--write-out", 'D': "--dump-header", 'm': "--max-time", 'x': "--proxy", 'U': "--proxy-user",
	'E': "--cert", 'c': "--cookie-jar", 'K': "--config",
}

// withValue are the options that describe the request and take a value.
var withValue = []string{
	"--request", "--header", "--data", "--data-ascii", "--data-raw", "--data-binary", "--data-urlencode", "--json",
	"--form", "--form-string", "--user", "--user-agent", "--referer", "--cookie", "--url", "--range",
	"--url-query", "--oauth2-bearer",
}

// reader gathers what the options say.
type reader struct {
	cmd      Command
	urls     []string
	data     []string
	query    []string
	form     [][2]string
	method   string
	get      bool
	head     bool
	json     bool
	authSeen bool
}

// Parse reads one command.
func Parse(text string) (Command, error) {
	words, err := split(text)
	if err != nil {
		return Command{}, err
	}

	// A copied line often keeps the prompt.
	if len(words) > 0 && words[0] == "$" {
		words = words[1:]
	}

	if len(words) == 0 || !isCurl(words[0]) {
		return Command{}, ErrNotCurl
	}

	var r reader

	words = words[1:]
	for i := 0; i < len(words); i++ {
		word := words[i]

		if word == "--" {
			r.urls = append(r.urls, words[i+1:]...)

			break
		}

		if len(word) < 2 || word[0] != '-' {
			r.urls = append(r.urls, word)

			continue
		}

		options, attached, err := expandOption(word)
		if err != nil {
			return Command{}, err
		}

		for _, opt := range options {
			if !needsValue(opt) {
				if err := r.flag(opt); err != nil {
					return Command{}, err
				}

				continue
			}

			value := attached
			if value == "" {
				i++
				if i >= len(words) {
					return Command{}, fmt.Errorf("%s needs a value", opt)
				}

				value = words[i]
			}

			if err := r.option(opt, value); err != nil {
				return Command{}, err
			}
		}
	}

	return r.finish()
}

func isCurl(word string) bool {
	word = strings.ToLower(word[strings.LastIndexAny(word, `/\`)+1:])

	return word == "curl" || word == "curl.exe"
}

// expandOption reads one word of options: a long one, or letters run
// together, where the first that takes a value has the rest of the word.
func expandOption(word string) (options []string, attached string, err error) {
	if strings.HasPrefix(word, "--") {
		return []string{word}, "", nil
	}

	for i := 1; i < len(word); i++ {
		opt, ok := short[word[i]]
		if !ok {
			return nil, "", fmt.Errorf("-%c is not an option this understands", word[i])
		}

		options = append(options, opt)

		if needsValue(opt) {
			return options, word[i+1:], nil
		}
	}

	return options, "", nil
}

func needsValue(opt string) bool {
	return slices.Contains(withValue, opt) || slices.Contains(takesValue, opt) || slices.Contains(takesValueQuietly, opt)
}

func (r *reader) flag(opt string) error {
	switch {
	case opt == "--get":
		r.get = true
	case opt == "--head":
		r.head = true
	case opt == "--http1.1":
		r.cmd.Proto = httpmsg.ProtoHTTP11
	case opt == "--http1.0":
		r.cmd.Proto = httpmsg.ProtoHTTP10
	case opt == "--http2":
		r.cmd.Proto = httpmsg.ProtoHTTP20
	case slices.Contains(flags, opt):
		r.cmd.Ignored = append(r.cmd.Ignored, opt)
	case slices.Contains(quiet, opt):
	default:
		return fmt.Errorf("%s is not an option this understands", opt)
	}

	return nil
}

func (r *reader) option(opt, value string) error {
	switch opt {
	case "--request":
		r.method = value
	case "--url":
		r.urls = append(r.urls, value)
	case "--header":
		return r.header(value)
	case "--user-agent":
		r.set("User-Agent", value)
	case "--referer":
		r.set("Referer", value)
	case "--range":
		r.set("Range", "bytes="+value)
	case "--cookie":
		// Without an = it is the name of a file.
		if !strings.Contains(value, "=") {
			return fmt.Errorf("--cookie reads the file %s, paste the cookies themselves", value)
		}

		r.set("Cookie", value)
	case "--user":
		if !r.authSeen {
			r.set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(value)))
		}
	case "--oauth2-bearer":
		r.set("Authorization", "Bearer "+value)
	case "--data", "--data-ascii", "--data-binary", "--json":
		if name, ok := strings.CutPrefix(value, "@"); ok {
			return fmt.Errorf("%s reads the file %s, paste its content instead", opt, name)
		}

		r.json = r.json || opt == "--json"
		r.data = append(r.data, value)
	case "--data-raw":
		r.data = append(r.data, value)
	case "--data-urlencode":
		encoded, err := urlencode(value)
		if err != nil {
			return err
		}

		r.data = append(r.data, encoded)
	case "--url-query":
		encoded, err := urlencode(value)
		if err != nil {
			return err
		}

		r.query = append(r.query, encoded)
	case "--form", "--form-string":
		name, content, ok := strings.Cut(value, "=")
		if !ok {
			return fmt.Errorf("%s needs name=value, not %s", opt, value)
		}

		if opt == "--form" && (strings.HasPrefix(content, "@") || strings.HasPrefix(content, "<")) {
			return fmt.Errorf("--form reads the file %s, which has to be put in by hand", content[1:])
		}

		r.form = append(r.form, [2]string{name, content})
	default:
		if slices.Contains(takesValue, opt) {
			r.cmd.Ignored = append(r.cmd.Ignored, opt)
		}
	}

	return nil
}

// header takes "Name: value". "Name:" asks curl to leave one of its own
// out, which here is not put in to begin with, and "Name;" sends it empty.
func (r *reader) header(line string) error {
	if strings.HasPrefix(line, "@") {
		return fmt.Errorf("--header reads the file %s, paste the headers themselves", line[1:])
	}

	if name, ok := strings.CutSuffix(line, ";"); ok && !strings.Contains(name, ":") {
		r.cmd.Headers = append(r.cmd.Headers, httpmsg.Header{Name: name})

		return nil
	}

	name, value, ok := strings.Cut(line, ":")
	name, value = strings.TrimSpace(name), strings.TrimSpace(value)

	if !ok || name == "" {
		return fmt.Errorf("%q is not a header", line)
	}

	if value == "" {
		return nil
	}

	r.authSeen = r.authSeen || strings.EqualFold(name, "Authorization")
	r.cmd.Headers = append(r.cmd.Headers, httpmsg.Header{Name: name, Value: value})

	return nil
}

// set is for the options that are a header by another name. One given
// with -H stands.
func (r *reader) set(name, value string) {
	if r.cmd.Headers.Get(name) == "" {
		r.cmd.Headers = append(r.cmd.Headers, httpmsg.Header{Name: name, Value: value})
	}
}

// urlencode reads the forms of --data-urlencode: content, =content and
// name=content.
func urlencode(value string) (string, error) {
	name, content, ok := strings.Cut(value, "=")
	if !ok {
		if strings.Contains(value, "@") {
			return "", fmt.Errorf("--data-urlencode reads a file in %s, paste its content instead", value)
		}

		return url.QueryEscape(value), nil
	}

	if name == "" {
		return url.QueryEscape(content), nil
	}

	return name + "=" + url.QueryEscape(content), nil
}

func (r *reader) finish() (Command, error) {
	switch len(r.urls) {
	case 0:
		return Command{}, errors.New("the command has no URL")
	case 1:
	default:
		return Command{}, fmt.Errorf("the command has %d URLs, and a request has one: %s", len(r.urls), strings.Join(r.urls, ", "))
	}

	c := r.cmd
	c.URL = r.urls[0]

	if !strings.Contains(c.URL, "://") && !strings.HasPrefix(c.URL, "${") {
		c.URL = "http://" + c.URL
	}

	sep := "&"
	if r.json {
		sep = ""
	}

	data := strings.Join(r.data, sep)
	query := r.query

	method := http.MethodGet

	switch {
	case r.get && data != "":
		query = append(query, data)
	case r.get:
	case r.data != nil:
		method = http.MethodPost
		c.Body = httpmsg.Body(data)

		if r.json {
			c.Headers = withDefault(c.Headers, "Content-Type", "application/json")
			c.Headers = withDefault(c.Headers, "Accept", "application/json")
		} else {
			c.Headers = withDefault(c.Headers, "Content-Type", "application/x-www-form-urlencoded")
		}
	case r.form != nil:
		method = http.MethodPost
		c.Headers, c.Body = multipart(c.Headers, r.form)
	}

	if r.head {
		method = http.MethodHead
	}

	if r.method != "" {
		method = strings.ToUpper(r.method)
	}

	c.Method = method

	if len(query) > 0 {
		base, fragment, hasFragment := strings.Cut(c.URL, "#")

		join := "?"
		if strings.Contains(base, "?") {
			join = "&"
		}

		c.URL = base + join + strings.Join(query, "&")
		if hasFragment {
			c.URL += "#" + fragment
		}
	}

	return c, nil
}

func withDefault(h httpmsg.Headers, name, value string) httpmsg.Headers {
	if h.Get(name) != "" {
		return h
	}

	return append(h, httpmsg.Header{Name: name, Value: value})
}

// multipart writes the --form fields out. The boundary is a fixed one,
// so the same command always reads the same.
func multipart(h httpmsg.Headers, form [][2]string) (httpmsg.Headers, httpmsg.Body) {
	const boundary = "----ihttp-form-boundary-7d1f0c52"

	quote := strings.NewReplacer(`\`, `\\`, `"`, `\"`)

	var b strings.Builder
	for _, f := range form {
		fmt.Fprintf(&b, "--%s\r\nContent-Disposition: form-data; name=\"%s\"\r\n\r\n%s\r\n", boundary, quote.Replace(f[0]), f[1])
	}

	fmt.Fprintf(&b, "--%s--\r\n", boundary)

	h = slices.DeleteFunc(h, func(x httpmsg.Header) bool { return strings.EqualFold(x.Name, "Content-Type") })

	return append(h, httpmsg.Header{Name: "Content-Type", Value: "multipart/form-data; boundary=" + boundary}), httpmsg.Body(b.String())
}

// split breaks a command into words the way a shell does: quotes of both
// kinds, $'...' with its escapes, a backslash, and a line that goes on
// after one. Nothing is expanded, so a $name stays as written.
func split(text string) ([]string, error) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if isCmd(text) {
		text = uncaret(text)
	}

	var (
		words []string
		word  strings.Builder
		open  bool
	)

	end := func() {
		if open {
			words = append(words, word.String())
			word.Reset()

			open = false
		}
	}

	for i := 0; i < len(text); i++ {
		c := text[i]

		switch {
		case c == '\n' || c == ' ' || c == '\t' || c == '\r':
			end()
		case c == '\\':
			i++
			if i < len(text) && text[i] != '\n' {
				word.WriteByte(text[i])

				open = true
			}
		case c == '\'':
			body, _, ok := strings.Cut(text[i+1:], "'")
			if !ok {
				return nil, errors.New("a single quote is not closed")
			}

			word.WriteString(body)

			open = true
			i += len(body) + 1
		case c == '$' && strings.HasPrefix(text[i:], "$'"):
			n, err := ansiC(&word, text[i+2:])
			if err != nil {
				return nil, err
			}

			open = true
			i += n + 1
		case c == '"':
			n, err := doubleQuoted(&word, text[i+1:])
			if err != nil {
				return nil, err
			}

			open = true
			i += n
		default:
			word.WriteByte(c)

			open = true
		}
	}

	end()

	return words, nil
}

// doubleQuoted reads up to the closing quote and answers with how many
// bytes that took, the quote included.
func doubleQuoted(out *strings.Builder, s string) (int, error) {
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '"':
			return i + 1, nil
		case s[i] == '\\' && i+1 < len(s) && s[i+1] == '\n':
			i++
		case s[i] == '\\' && i+1 < len(s) && strings.IndexByte("\"\\$`", s[i+1]) >= 0:
			i++
			out.WriteByte(s[i])
		default:
			out.WriteByte(s[i])
		}
	}

	return 0, errors.New("a double quote is not closed")
}

// ansiC reads a $'...' string, which is how a browser writes a body with
// a quote or a line break in it.
func ansiC(out *strings.Builder, s string) (int, error) {
	plain := map[byte]byte{
		'n': '\n', 'r': '\r', 't': '\t', 'a': '\a', 'b': '\b', 'f': '\f', 'v': '\v', 'e': 0x1b, 'E': 0x1b,
		'\\': '\\', '\'': '\'', '"': '"', '?': '?',
	}
	digits := map[byte]int{'x': 2, 'u': 4, 'U': 8}

	for i := 0; i < len(s); i++ {
		if s[i] == '\'' {
			return i + 1, nil
		}

		if s[i] != '\\' || i+1 >= len(s) {
			out.WriteByte(s[i])

			continue
		}

		i++

		if b, ok := plain[s[i]]; ok {
			out.WriteByte(b)

			continue
		}

		limit, ok := digits[s[i]]
		if !ok {
			out.WriteByte('\\')
			out.WriteByte(s[i])

			continue
		}

		end := i + 1
		for end < len(s) && end <= i+limit && strings.IndexByte("0123456789abcdefABCDEF", s[end]) >= 0 {
			end++
		}

		v, err := strconv.ParseUint(s[i+1:end], 16, 32)
		if err != nil {
			return 0, fmt.Errorf("a \\%c escape without its digits", s[i])
		}

		if s[i] == 'x' {
			out.WriteByte(byte(v))
		} else {
			out.Write(utf8.AppendRune(nil, rune(v)))
		}

		i = end - 1
	}

	return 0, errors.New("a $' quote is not closed")
}

// isCmd recognises a command written for cmd.exe, where a caret escapes.
func isCmd(text string) bool {
	return strings.Contains(text, `^"`) || strings.Contains(text, "^\n")
}

// uncaret takes the carets of cmd.exe off, which leaves double quotes
// with backslash escapes in them.
func uncaret(text string) string {
	var b strings.Builder

	for i := 0; i < len(text); i++ {
		if text[i] != '^' || i+1 >= len(text) {
			b.WriteByte(text[i])

			continue
		}

		i++

		if text[i] == '\n' {
			b.WriteByte(' ')
		} else {
			b.WriteByte(text[i])
		}
	}

	return b.String()
}
