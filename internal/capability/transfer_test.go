package capability

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTransferRedirectRefusedAndRuntimeCancellation(t *testing.T) {
	var forwarded atomic.Int32
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { forwarded.Add(1) }))
	defer dest.Close()
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, dest.URL, 307)
			return
		}
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	r := New(Config{Providers: map[string]ProviderConfig{"api": {Type: "http", URL: server.URL}}}, 4096)
	result, e := r.Transfer(context.Background(), Request{Action: "request", Target: "api", Method: "GET", Path: "/redirect"}, TransferOptions{Download: io.Discard, MaxBytes: 1024})
	if e == nil || forwarded.Load() != 0 || !result.InvocationAttempted {
		t.Fatal("redirect followed", result, e)
	}
	done := make(chan error, 1)
	go func() {
		_, e := r.Transfer(context.Background(), Request{Action: "request", Target: "api", Method: "GET", Path: "/wait"}, TransferOptions{Download: io.Discard, MaxBytes: 1024})
		done <- e
	}()
	<-started
	r.Close()
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("cancel success")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("runtime close failed to cancel transfer")
	}
}

func TestTransferChunkedBudgetAndUploadChangeUnknown(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.Copy(io.Discard, r.Body)
		if r.Method == "GET" {
			w.(http.Flusher).Flush()
			w.Write(bytes.Repeat([]byte("x"), 300))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{}`))
	}))
	defer server.Close()
	r := New(Config{Providers: map[string]ProviderConfig{"api": {Type: "http", URL: server.URL}}}, 1024)
	defer r.Close()
	var sink bytes.Buffer
	result, e := r.Transfer(context.Background(), Request{Action: "request", Target: "api", Method: "GET", Path: "/"}, TransferOptions{Download: &sink, MaxBytes: 100})
	if e == nil || sink.Len() > 100 || result.Download.SHA256 != "" {
		t.Fatal("oversize accepted", result, e, sink.Len())
	}
	result, e = r.Transfer(context.Background(), Request{Action: "request", Target: "api", Method: "POST", Path: "/"}, TransferOptions{Upload: strings.NewReader("abc"), UploadLength: 3, ContentType: "application/octet-stream", MaxBytes: 100, CheckUpload: func() error { return errors.New("private filepath must not leak") }})
	if e == nil || !result.InvocationAttempted || strings.Contains(e.Error(), "filepath") || calls.Load() != 2 {
		t.Fatal(result, e, calls.Load())
	}
	result, e = r.Transfer(context.Background(), Request{Action: "request", Target: "api", Method: "POST", Path: "/"}, TransferOptions{Upload: strings.NewReader(""), UploadLength: 0, ContentType: "application/octet-stream", MaxBytes: 100})
	if e != nil || result.Upload.Bytes != 0 || len(result.Upload.SHA256) != 64 {
		t.Fatal("empty upload", result, e)
	}
}

func TestTransferMissingCredentialFailsBeforeUpload(t *testing.T) {
	t.Setenv("TRANSFER_MISSING_CREDENTIAL", "")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer server.Close()
	runtime := New(Config{Providers: map[string]ProviderConfig{"api": {Type: "http", URL: server.URL, Headers: map[string]string{"Authorization": "Bearer ${TRANSFER_MISSING_CREDENTIAL}"}}}}, 1024)
	defer runtime.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result, e := runtime.Transfer(ctx, Request{Action: "request", Target: "api", Method: "POST", Path: "/"}, TransferOptions{Upload: strings.NewReader("secret binary data"), UploadLength: 18, ContentType: "application/octet-stream", MaxBytes: 100})
	code, _ := ErrorDetails(e)
	if e == nil || code == "TRANSFER_OUTCOME_UNKNOWN" || calls.Load() != 0 || result.Upload.SHA256 != "" {
		t.Fatal("credential error masked or uploaded", result, code, e, calls.Load())
	}
}
