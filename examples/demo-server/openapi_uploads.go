package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
)

type uploadedBytes struct {
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

func summarizeUploadedBytes(src io.Reader) (uploadedBytes, error) {
	digest := sha256.New()
	n, err := io.Copy(digest, src)
	return uploadedBytes{Bytes: n, SHA256: hex.EncodeToString(digest.Sum(nil))}, err
}

// registerOpenAPIUploadDemo verifies local wire encodings and returns digests.
// The request bodies are never written to disk or included in a response.
func registerOpenAPIUploadDemo(mux *http.ServeMux) {
	var requests atomic.Uint64
	mux.HandleFunc("GET /uploads/count", func(w http.ResponseWriter, _ *http.Request) {
		writeUploadDemoJSON(w, map[string]uint64{"requests": requests.Load()})
	})
	register := func(path, methods, want string, inspect func(*http.Request, string, map[string]string) (map[string]any, error)) {
		mux.HandleFunc(methods+" "+path, func(w http.ResponseWriter, r *http.Request) {
			call := requests.Add(1)
			kind, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if want != "" && (err != nil || kind != want) {
				http.Error(w, "unexpected upload content type", http.StatusUnsupportedMediaType)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
			result, err := inspect(r, kind, params)
			if err != nil {
				http.Error(w, "invalid upload payload", http.StatusBadRequest)
				return
			}
			result["method"] = r.Method
			result["contentType"] = kind
			result["request"] = call
			writeUploadDemoJSON(w, result)
		})
	}
	raw := func(r *http.Request, _ string, _ map[string]string) (map[string]any, error) {
		data, err := summarizeUploadedBytes(r.Body)
		return map[string]any{"file": data}, err
	}
	parts := func(r *http.Request, _ string, params map[string]string) (map[string]any, error) {
		if params["boundary"] == "" {
			return nil, errors.New("missing multipart boundary")
		}
		reader := multipart.NewReader(r.Body, params["boundary"])
		items := []any{}
		for {
			part, err := reader.NextRawPart()
			if errors.Is(err, io.EOF) {
				return map[string]any{"parts": items}, nil
			}
			if err != nil || len(items) >= 96 {
				return nil, errors.New("invalid multipart")
			}
			data, err := summarizeUploadedBytes(part)
			_ = part.Close()
			if err != nil {
				return nil, err
			}
			items = append(items, map[string]any{
				"field": part.FormName(), "filename": part.FileName(), "contentType": part.Header.Get("Content-Type"),
				"contentID": part.Header.Get("Content-ID"), "file": data,
			})
		}
	}
	base64Payload := func(value string, encoding *base64.Encoding) (uploadedBytes, error) {
		return summarizeUploadedBytes(base64.NewDecoder(encoding, strings.NewReader(value)))
	}
	form := func(r *http.Request, _ string, _ map[string]string) (map[string]any, error) {
		wire, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		values, err := url.ParseQuery(string(wire))
		if err != nil || len(values["file"]) != 1 {
			return nil, errors.New("invalid file field")
		}
		file, err := base64Payload(values.Get("file"), base64.StdEncoding)
		if err != nil {
			return nil, err
		}
		payload, err := summarizeUploadedBytes(bytes.NewReader(wire))
		return map[string]any{"file": file, "wire": payload, "escapedPlus": bytes.Contains(wire, []byte("%2B"))}, err
	}
	register("/uploads/pdf", "PUT", "application/pdf", raw)
	register("/uploads/container", "POST", "application/vnd.skill-cli.bundle", raw)
	register("/uploads/attach", "POST", "multipart/form-data", parts)
	register("/uploads/legacy", "POST", "multipart/form-data", parts)
	register("/uploads/mixed", "POST", "multipart/mixed", parts)
	register("/uploads/related", "POST", "multipart/related", parts)
	register("/uploads/form", "POST", "application/x-www-form-urlencoded", form)
	register("/uploads/ingest", "POST", "", func(r *http.Request, kind string, params map[string]string) (map[string]any, error) {
		if kind == "application/x-www-form-urlencoded" {
			return form(r, kind, params)
		}
		if kind != "application/json" {
			return nil, errors.New("expected JSON or form data")
		}
		var body struct {
			File string `json:"file"`
		}
		decoder := json.NewDecoder(r.Body)
		if err := decoder.Decode(&body); err != nil || decoder.Decode(new(any)) != io.EOF {
			return nil, errors.New("invalid JSON body")
		}
		payload, err := base64Payload(body.File, base64.StdEncoding)
		return map[string]any{"file": payload}, err
	})
	register("/uploads/text", "POST", "text/plain", func(r *http.Request, _ string, _ map[string]string) (map[string]any, error) {
		payload, err := summarizeUploadedBytes(base64.NewDecoder(base64.StdEncoding, r.Body))
		return map[string]any{"file": payload}, err
	})
	register("/uploads/xml", "POST", "application/xml", func(r *http.Request, _ string, _ map[string]string) (map[string]any, error) {
		var body struct {
			XMLName xml.Name `xml:"Upload"`
			Title   string   `xml:"title"`
			File    string   `xml:"file"`
		}
		if err := xml.NewDecoder(r.Body).Decode(&body); err != nil {
			return nil, err
		}
		payload, err := base64Payload(body.File, base64.StdEncoding)
		title, _ := summarizeUploadedBytes(strings.NewReader(body.Title))
		return map[string]any{"file": payload, "title": title}, err
	})
	register("/uploads/params/{pathFile}", "POST", "", func(r *http.Request, _ string, _ map[string]string) (map[string]any, error) {
		query := r.URL.Query()
		if len(query["file"]) != 1 {
			return nil, errors.New("invalid query field")
		}
		values := map[string]string{"query": query.Get("file"), "path": r.PathValue("pathFile"), "header": r.Header.Get("X-Upload-File")}
		decoded := map[string]any{}
		for name, value := range values {
			payload, err := base64Payload(value, base64.RawURLEncoding)
			if err != nil {
				return nil, err
			}
			decoded[name] = payload
		}
		return map[string]any{"files": decoded}, nil
	})
}

func writeUploadDemoJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
