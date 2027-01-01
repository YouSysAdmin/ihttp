package server

import (
	"net/netip"
	"regexp"
	"strings"
	"testing"
)

func TestPhoneAddressesFollowTheListener(t *testing.T) {
	// Loopback alone is out of a phone's reach.
	out, err := phoneAddresses("127.0.0.1:6080")
	if err != nil || out.Reachable || len(out.Addresses) != 0 || out.Port != "6080" {
		t.Errorf("loopback: %+v, %v", out, err)
	}

	out, err = phoneAddresses(":6080")
	if err != nil {
		t.Fatal(err)
	}

	for _, a := range out.Addresses {
		addr, err := netip.ParseAddr(a.Host)
		if err != nil || addr.IsLoopback() || a.URL != "http://"+a.Host+":6080/" {
			t.Errorf("address %+v, %v", a, err)
		}
	}

	if _, err := phoneAddresses("nonsense"); err == nil {
		t.Error("an address without a port was accepted")
	}
}

// The path has to cover the same modules the code has: the three finder
// patterns are solid seven-module bars at known places.
func TestQRCodePath(t *testing.T) {
	code, err := qrCode("http://192.168.1.10:6080/")
	if err != nil {
		t.Fatal(err)
	}

	if code.Size < 21 || !regexp.MustCompile(`^(M\d+ \d+h\d+v1h-\d+z)+$`).MatchString(code.Path) {
		t.Fatalf("size %d, path %.60s", code.Size, code.Path)
	}

	for _, bar := range []string{"M0 0h7v1h-7z", "M0 6h7v1h-7z"} {
		if !strings.Contains(code.Path, bar) {
			t.Errorf("the finder pattern bar %s is missing", bar)
		}
	}
}
