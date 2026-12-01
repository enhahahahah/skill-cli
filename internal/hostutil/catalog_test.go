package hostutil

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCatalogDestinationAndDialGuard(t *testing.T) {
	for _, raw := range []string{"http://example.com", "https://127.0.0.1", "https://[::1]", "https://169.254.169.254", "https://10.0.0.1", "https://localhost", "https://100.64.0.1", "https://user:secret@example.com"} {
		if CatalogDestination(raw, "https://catalog.example/config.json") == nil {
			t.Fatal("accepted unsafe destination")
		}
	}
	for _, ip := range []string{"127.0.0.1", "::1", "169.254.169.254", "10.0.0.1", "192.0.2.1", "100.64.0.1", "2001:db8::1"} {
		if publicIP(net.ParseIP(ip)) {
			t.Fatal("accepted private or reserved IP")
		}
	}
	if !publicIP(net.ParseIP("1.1.1.1")) {
		t.Fatal("public IP refused")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL, nil)
	blocked := CatalogTransport("https://catalog.example/config.json")
	defer blocked.CloseIdleConnections()
	if resp, err := blocked.RoundTrip(req); err == nil {
		resp.Body.Close()
		t.Fatal("dial guard reached loopback")
	}
	local := CatalogTransport(srv.URL + "/config.json")
	defer local.CloseIdleConnections()
	resp, err := local.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}
