package netguard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
)

func TestIsPublic_RefusesEveryAddressInsideTheDeployment(t *testing.T) {
	// One address per range, chosen inside it, plus the edges where a range
	// boundary written one bit off would let a neighbor through.
	internal := []string{
		"0.0.0.0", "0.255.255.255",
		"10.20.30.40", "10.255.255.255",
		"100.64.0.1", "100.127.255.255",
		"127.0.0.1", "127.255.255.254",
		"169.254.169.254",
		"172.16.0.1", "172.17.0.1", "172.31.255.255",
		"192.0.0.8",
		"192.0.2.10",
		"192.88.99.1",
		"192.168.1.10",
		"198.18.0.1", "198.19.255.255",
		"198.51.100.7",
		"203.0.113.9",
		"224.0.0.1", "239.255.255.250",
		"240.0.0.1", "255.255.255.255",
		"::", "::1",
		"::a00:1", "::a9fe:a9fe", "::7f00:1", "::ffff:ffff", // IPv4-compatible: 10.0.0.1, 169.254.169.254, 127.0.0.1, edge
		"::ffff:10.20.30.40", "::ffff:127.0.0.1", "::ffff:169.254.169.254",
		"64:ff9b::a00:3",
		"64:ff9b:1::1",
		"100::1",
		"2001::1", "2001:1ff:ffff::1",
		"2001:db8::1",
		"2002:a00:3::1",
		"fc00::1", "fd12:3456::1",
		"fe80::1", "febf::1",
		"fec0::1", "feff::1",
		"ff02::1",
	}
	for _, s := range internal {
		if IsPublic(netip.MustParseAddr(s)) {
			t.Errorf("IsPublic(%s) = true, want false", s)
		}
	}
	if IsPublic(netip.MustParseAddr("fe80::1%eth0")) {
		t.Error("IsPublic(fe80::1 with zone eth0) = true: an address with a zone is never public")
	}
	if IsPublic(netip.Addr{}) {
		t.Error("IsPublic(zero Addr) = true, want false")
	}
}

func TestIsPublic_AcceptsOrdinaryInternetAddresses(t *testing.T) {
	// The neighbors just outside the ranges above must stay reachable,
	// otherwise a CA hosted on such an address could never be reached.
	public := []string{
		"1.1.1.1", "8.8.8.8", "9.9.9.9",
		"11.0.0.1", "9.255.255.255",
		"100.63.255.255", "100.128.0.1",
		"126.255.255.255", "128.0.0.1",
		"169.253.255.255", "169.255.0.1",
		"172.15.255.255", "172.32.0.1",
		"192.167.255.255", "192.169.0.1",
		"198.17.255.255", "198.20.0.1",
		"223.255.255.254",
		"::ffff:8.8.8.8",
		"::1:0:0", // just past ::/96
		"2606:4700:4700::1111", "2001:200::1", "2003::1", "fbff::1",
	}
	for _, s := range public {
		if !IsPublic(netip.MustParseAddr(s)) {
			t.Errorf("IsPublic(%s) = false, want true", s)
		}
	}
}

func TestControl_TheDialedAddressDecides(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	guarded := &http.Client{Transport: &http.Transport{
		DialContext: (&net.Dialer{Control: Control(IsPublic)}).DialContext,
	}}
	for _, target := range []string{
		"http://127.0.0.1:" + port + "/",
		"http://localhost:" + port + "/", // a name: refused once resolved
	} {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, target, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := guarded.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			t.Fatalf("POST %s went through the guard", target)
		}
		if !errors.Is(err, ErrNotPublic) {
			t.Errorf("POST %s failed with %v, want ErrNotPublic", target, err)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("the internal server received %d requests, want 0", n)
	}

	// The same dialer with a permissive rule connects: what refused above was
	// the rule, not a broken dialer.
	open := &http.Client{Transport: &http.Transport{
		DialContext: (&net.Dialer{Control: Control(func(netip.Addr) bool { return true })}).DialContext,
	}}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := open.Do(req)
	if err != nil {
		t.Fatalf("permissive dialer: %v", err)
	}
	_ = resp.Body.Close()
	if n := hits.Load(); n != 1 {
		t.Fatalf("the server received %d requests through the permissive dialer, want 1", n)
	}
}
