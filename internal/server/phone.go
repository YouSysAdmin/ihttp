package server

import (
	"cmp"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"rsc.io/qr"

	"github.com/yousysadmin/ihttp/internal/core/response"
)

// PhoneResponse is the body of GET /api/phone: where another device on
// the network finds this proxy.
type PhoneResponse struct {
	// Reachable is false when the proxy listens on this machine alone,
	// and then there are no addresses.
	Reachable bool           `json:"reachable"`
	Port      string         `json:"port"`
	Addresses []PhoneAddress `json:"addresses"`
}

// PhoneAddress is one address of this machine. URL is the landing page
// on the proxy's own port, which opens before the phone is set up and
// carries the certificate and what to type.
type PhoneAddress struct {
	Interface string `json:"interface"`
	Host      string `json:"host"`
	URL       string `json:"url"`
	QR        QRCode `json:"qr"`
}

// QRCode is the code as an SVG path over a Size by Size grid, one unit a
// module, without the quiet zone.
type QRCode struct {
	Size int    `json:"size"`
	Path string `json:"path"`
}

func phoneHandler(d Deps) response.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		out, err := phoneAddresses(d.Info.ProxyAddr)
		if err != nil {
			return err
		}

		response.JSON(w, http.StatusOK, out)

		return nil
	}
}

func phoneAddresses(listen string) (PhoneResponse, error) {
	out := PhoneResponse{Addresses: []PhoneAddress{}}

	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return out, fmt.Errorf("server: proxy address %q: %w", listen, err)
	}

	out.Port = port

	found, err := hostAddresses(host)
	if err != nil {
		return out, err
	}

	out.Reachable = len(found) > 0

	for _, a := range found {
		u := "http://" + net.JoinHostPort(a.addr.String(), port) + "/"

		code, err := qrCode(u)
		if err != nil {
			return out, err
		}

		out.Addresses = append(out.Addresses, PhoneAddress{Interface: a.iface, Host: a.addr.String(), URL: u, QR: code})
	}

	return out, nil
}

type hostAddress struct {
	iface string
	addr  netip.Addr
}

// virtual are the prefixes of interfaces that lead to containers and
// virtual machines on this host and to no phone.
var virtual = []string{"docker", "br-", "veth", "virbr", "vmnet", "vboxnet", "cni", "podman"}

// hostAddresses lists the IPv4 addresses the proxy can be reached at from
// another device, given the host it listens on. The home and office
// ranges come first, a VPN after them.
func hostAddresses(listen string) ([]hostAddress, error) {
	only, err := netip.ParseAddr(listen)
	every := listen == "" || (err == nil && only.IsUnspecified())

	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("server: list network interfaces: %w", err)
	}

	var out []hostAddress

	for _, i := range ifaces {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}

		addrs, err := i.Addrs()
		if err != nil {
			continue
		}

		for _, a := range addrs {
			prefix, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}

			addr := prefix.Addr().Unmap()
			if !addr.Is4() || addr.IsLinkLocalUnicast() || (!every && addr != only.Unmap()) {
				continue
			}

			isVirtual := slices.ContainsFunc(virtual, func(p string) bool { return strings.HasPrefix(i.Name, p) })
			if every && isVirtual {
				continue
			}

			out = append(out, hostAddress{iface: i.Name, addr: addr})
		}
	}

	slices.SortStableFunc(out, func(a, b hostAddress) int {
		rank := func(x hostAddress) int {
			if x.addr.IsPrivate() {
				return 0
			}

			return 1
		}

		return cmp.Compare(rank(a), rank(b))
	})

	return out, nil
}

// qrCode draws text, a row of modules at a time.
func qrCode(text string) (QRCode, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return QRCode{}, fmt.Errorf("server: qr code: %w", err)
	}

	var b strings.Builder

	for y := range code.Size {
		for x := 0; x < code.Size; {
			if !code.Black(x, y) {
				x++

				continue
			}

			start := x
			for x < code.Size && code.Black(x, y) {
				x++
			}

			fmt.Fprintf(&b, "M%d %dh%dv1h-%dz", start, y, x-start, x-start)
		}
	}

	return QRCode{Size: code.Size, Path: b.String()}, nil
}
