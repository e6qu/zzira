package main

import (
	"net/http"
	"strconv"
	"strings"
)

var staticCompressible = map[string]string{
	"app.js":              "text/javascript; charset=utf-8",
	"css/workspace.css":   "text/css; charset=utf-8",
	"sqlite/sqlite3.wasm": "application/wasm",
	"zzira-worker.wasm":   "application/wasm",
}

func staticAssets(root http.FileSystem) http.Handler {
	files := http.FileServer(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if contentType := staticCompressible[name]; contentType != "" {
			w.Header().Add("Vary", "Accept-Encoding")
			if r.Header.Get("Range") == "" && acceptsGzip(r.Header.Values("Accept-Encoding")) {
				if serveCompressedAsset(w, r, root, name, contentType) {
					return
				}
			}
		}
		files.ServeHTTP(w, r)
	})
}

func acceptsGzip(headers []string) bool {
	wildcard := false
	for _, header := range headers {
		for _, encoding := range strings.Split(header, ",") {
			name, params, _ := strings.Cut(encoding, ";")
			quality := 1.0
			if key, value, ok := strings.Cut(strings.TrimSpace(params), "="); ok && strings.EqualFold(strings.TrimSpace(key), "q") {
				var err error
				quality, err = strconv.ParseFloat(strings.TrimSpace(value), 64)
				if err != nil {
					quality = 0
				}
			}
			acceptable := quality > 0 && quality <= 1
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "gzip":
				return acceptable
			case "*":
				wildcard = acceptable
			}
		}
	}
	return wildcard
}

func serveCompressedAsset(w http.ResponseWriter, r *http.Request, root http.FileSystem, name, contentType string) bool {
	compressed, err := root.Open(name + ".gz")
	if err != nil {
		return false
	}
	defer func() { _ = compressed.Close() }()
	info, err := compressed.Stat()
	if err != nil || info.IsDir() {
		return false
	}
	source, err := root.Open(name)
	if err != nil {
		return false
	}
	defer func() { _ = source.Close() }()
	original, err := source.Stat()
	if err != nil || info.ModTime().Before(original.ModTime()) {
		return false
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Encoding", "gzip")
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	http.ServeContent(w, r, name, info.ModTime(), compressed)
	return true
}
