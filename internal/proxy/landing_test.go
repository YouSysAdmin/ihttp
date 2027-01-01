package proxy

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yousysadmin/ihttp/internal/core/certgen"
)

func TestLandingPageTellsAnotherDeviceWhatToType(t *testing.T) {
	cert, key, err := certgen.MintCA("test", "ihttp")
	if err != nil {
		t.Fatal(err)
	}

	ca, err := certgen.New(cert, key)
	if err != nil {
		t.Fatal(err)
	}

	h := newLanding(ca, "http://localhost:6081")

	open := func(path, from string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "192.168.1.10:6080"
		req.RemoteAddr = from

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		return rec
	}

	phone := open("/", "192.168.1.77:50000").Body.String()
	for _, want := range []string{"<code>192.168.1.10</code>", "<code>6080</code>", `href="/ca.crt"`} {
		if !strings.Contains(phone, want) {
			t.Errorf("the page for a phone lacks %s", want)
		}
	}

	if strings.Contains(phone, "localhost:6081") {
		t.Error("the page sends a phone to a console it cannot reach")
	}

	if here := open("/", "127.0.0.1:50000").Body.String(); !strings.Contains(here, "localhost:6081") || strings.Contains(here, "192.168.1.10") {
		t.Error("the page for this machine is not the one with the console")
	}

	crt := open("/ca.crt", "192.168.1.77:50000")
	if crt.Header().Get("Content-Type") != "application/x-x509-ca-cert" || !strings.HasPrefix(crt.Body.String(), "-----BEGIN CERTIFICATE") {
		t.Errorf("ca.crt came as %v", crt.Header())
	}
}
