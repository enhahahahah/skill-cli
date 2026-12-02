package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
)

// These loopback fixtures consume bytes in memory and never create remote files.
func registerFileTransferDemo(mux *http.ServeMux) {
	mux.HandleFunc("POST /files/raw", func(w http.ResponseWriter, r *http.Request) {
		b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<20))
		if e != nil {
			http.Error(w, "body too large", 413)
			return
		}
		sum := sha256.Sum256(b)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"bytes": len(b), "sha256": hex.EncodeToString(sum[:])})
	})
	mux.HandleFunc("POST /files/multipart", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
		reader, e := r.MultipartReader()
		if e != nil {
			http.Error(w, "multipart required", 400)
			return
		}
		items := []map[string]any{}
		for {
			part, e := reader.NextPart()
			if e == io.EOF {
				break
			}
			if e != nil || len(items) >= 96 {
				http.Error(w, "invalid multipart body", 400)
				return
			}
			hash := sha256.New()
			n, e := io.Copy(hash, part)
			if e != nil {
				http.Error(w, "invalid part", 400)
				return
			}
			items = append(items, map[string]any{"field": part.FormName(), "bytes": n, "sha256": hex.EncodeToString(hash.Sum(nil))})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"parts": items})
	})
	mux.HandleFunc("GET /files/download", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte("skill-cli demo binary\n\x00\xff\n"))
	})
}
