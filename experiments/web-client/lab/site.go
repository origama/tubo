package main

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed site/*
var files embed.FS

// Plain HTTP application. No Tubo-specific URLs, scripts or credentials.
func privateSite(host, stamp string) http.Handler {
	var requests, active atomic.Int32
	var mu sync.Mutex
	var message string
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(must(fs.Sub(files, "site"))))
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		last := message
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"host": host, "stamp": stamp, "time": time.Now().UTC().Format("15:04:05"), "requests": requests.Load(), "message": last})
	})
	mux.HandleFunc("GET /api/sample", func(w http.ResponseWriter, r *http.Request) {
		slot := r.URL.Query().Get("slot")
		if slot != "1" && slot != "2" && slot != "3" {
			http.Error(w, "slot", 400)
			return
		}
		n := active.Add(1)
		defer active.Add(-1)
		event(map[string]int32{"parallel": n})
		time.Sleep(350 * time.Millisecond) // make overlapping HTTP handlers observable
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"slot": slot, "stamp": stamp})
	})
	mux.HandleFunc("POST /api/messages", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Text string `json:"text"`
		}
		if r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&input) != nil || strings.TrimSpace(input.Text) == "" || len(input.Text) > 512 {
			http.Error(w, "invalid", 400)
			return
		}
		mu.Lock()
		message = input.Text
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(input)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		event(map[string]string{"request": r.Method + " " + r.URL.Path})
		mux.ServeHTTP(w, r)
	})
}
