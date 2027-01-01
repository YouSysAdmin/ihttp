package proxy

import (
	"html/template"
	"net"
	"net/http"
	"net/netip"

	"github.com/yousysadmin/ihttp/internal/core/certgen"
)

// landingHost is the name a browser configured to use the proxy can
// visit to reach the landing page and the certificate, the way mitm.it works for mitmproxy.
const landingHost = "ihttp.proxy"

var landingPage = template.Must(template.New("landing").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>ihttp proxy</title>
<meta name="viewport" content="width=device-width, initial-scale=1">
<style>
  :root { color-scheme: light dark; }
  body { font: 15px/1.6 -apple-system, BlinkMacSystemFont, "Segoe UI", system-ui, sans-serif;
         max-width: 36rem; margin: 10vh auto; padding: 0 1.5rem; color: #0a0a0a; background: #fafafa; }
  @media (prefers-color-scheme: dark) { body { color: #fafafa; background: #0a0a0a; } }
  h1 { font-size: 1.4rem; margin: 0 0 .5rem; }
  p { margin: .5rem 0 1rem; opacity: .8; }
  a.btn { display: inline-block; padding: .55rem 1rem; border-radius: .5rem; border: 1px solid currentColor;
          text-decoration: none; color: inherit; margin-right: .5rem; }
  code { font-family: ui-monospace, Menlo, monospace; }
  h2 { font-size: 1rem; margin: 1.5rem 0 .25rem; }
  ol { margin: .25rem 0; padding-left: 1.25rem; opacity: .8; }
</style>
</head>
<body>
<h1>ihttp proxy</h1>
<p>This port is the MITM proxy. Point a browser or a tool at it and open the console to see what passes through.</p>
<p>
  {{if .Console}}<a class="btn" href="{{.Console}}">Open the console</a>{{end}}
  <a class="btn" href="{{if .Remote}}/ca.crt{{else}}/ca.pem{{end}}">Download the CA certificate</a>
</p>
{{if .Host}}
<h2>On this device</h2>
<ol>
  <li>In the settings of the Wi-Fi network set the proxy to manual: server <code>{{.Host}}</code>, port <code>{{.Port}}</code>.</li>
  <li>Download the certificate above and install it.
    On iOS: Settings, Profile Downloaded, then General, About, Certificate Trust Settings, and switch it on.
    On Android: Settings, Security, Install a certificate, CA certificate.</li>
  <li>Take the proxy off again when you are done, or the device is offline without ihttp.</li>
</ol>
<p>Android apps trust a certificate installed this way only when they were built to, which most are not. Browsers do.</p>
{{else}}
<p>Install the certificate in your trust store so HTTPS sites load without warnings, or run <code>ihttp cert install</code>.</p>
{{end}}
</body>
</html>
`))

// landing fills the page. Remote is a visitor from another device, and
// Host and Port tell them where the proxy is, when they came to it by its
// address and not through it.
type landing struct {
	Console    string
	Remote     bool
	Host, Port string
}

func fromHere(r *http.Request) bool {
	addr, err := netip.ParseAddrPort(r.RemoteAddr)

	return err != nil || addr.Addr().Unmap().IsLoopback()
}

// newLanding answers requests addressed to the proxy itself.
func newLanding(ca *certgen.Authority, consoleURL string) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /ca.pem", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-pem-file")
		w.Header().Set("Content-Disposition", `attachment; filename="ihttp-ca.pem"`)
		_, _ = w.Write(ca.CAPEM())
	})

	// The type a phone takes for a certificate to install rather than for
	// a file to keep.
	mux.HandleFunc("GET /ca.crt", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-x509-ca-cert")
		w.Header().Set("Content-Disposition", `attachment; filename="ihttp-ca.crt"`)
		_, _ = w.Write(ca.CAPEM())
	})

	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")

		page := landing{Console: consoleURL}

		// From another device the console is out of reach, since it only
		// listens here, and what to type is the address that was opened.
		if !fromHere(r) {
			page.Console, page.Remote = "", true
			page.Host, page.Port, _ = net.SplitHostPort(r.Host)
		}

		_ = landingPage.Execute(w, page)
	})

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	})

	return mux
}
