package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

func registerSSEDemo(mux *http.ServeMux) {
	mux.HandleFunc("GET /jobs/{jobId}/events", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("jobId"), 10, 64)
		if err != nil || id <= 0 {
			http.Error(w, "jobId must be positive", http.StatusBadRequest)
			return
		}
		writeJobEvents(w, r)
	})
	mux.HandleFunc("POST /jobs", func(w http.ResponseWriter, r *http.Request) {
		var args struct {
			JobID int64 `json:"jobId"`
		}
		body := http.MaxBytesReader(w, r.Body, 4096)
		if err := json.NewDecoder(body).Decode(&args); err != nil || args.JobID <= 0 {
			http.Error(w, "jobId must be positive", http.StatusBadRequest)
			return
		}
		writeJobEvents(w, r)
	})
}

func writeJobEvents(w http.ResponseWriter, r *http.Request) {
	output := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	frames := []struct {
		event string
		data  string
	}{
		{"progress", `{"percent":20}`},
		{"progress", `{"percent":60}`},
		{"completed", `{"resultId":"r123"}`},
	}
	for i, frame := range frames {
		if i > 0 {
			timer := time.NewTimer(700 * time.Millisecond)
			select {
			case <-r.Context().Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", 41+i, frame.event, frame.data); err != nil {
			return
		}
		if err := output.Flush(); err != nil {
			return
		}
	}
}
