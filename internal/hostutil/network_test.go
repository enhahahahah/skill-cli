package hostutil

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestProxyRoutingAndBypass(t *testing.T) {
	var calls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Host != "service.invalid" {
			t.Error(r.URL)
		}
		w.Write([]byte("ok"))
	}))
	defer proxy.Close()
	if e := SetProxy(proxy.URL, ".internal.test,10.0.0.0/8"); e != nil {
		t.Fatal(e)
	}
	defer SetProxy("", "")
	client := &http.Client{Transport: Transport()}
	defer client.CloseIdleConnections()
	resp, e := client.Get("http://service.invalid/path")
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if calls.Load() != 1 {
		t.Fatal("proxy not used")
	}
	for _, host := range []string{"localhost", "127.0.0.1", "a.internal.test", "10.2.3.4"} {
		if !bypass(host, ".internal.test,10.0.0.0/8") {
			t.Fatal(host)
		}
	}
	if ValidateProxy("http://user:secret@localhost:1") == nil {
		t.Fatal("accepted proxy credentials")
	}
}
func TestSourceSizeAndRedirect(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/large", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("123456")) })
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/large", 302) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	for _, path := range []string{"/large", "/redirect"} {
		if _, e := Fetch(context.Background(), srv.URL+path, 3); e == nil {
			t.Fatal("accepted", path)
		}
	}
	if RemoteURL("https://example.com/config?token=secret") == nil {
		t.Fatal("source query accepted")
	}
}
