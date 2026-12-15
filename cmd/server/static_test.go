package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
	"time"
)

func TestStaticAssetRepresentations(t *testing.T) {
	plain := []byte("public browser asset")
	var encoded bytes.Buffer
	writer := gzip.NewWriter(&encoded)
	if _, err := writer.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	files := fstest.MapFS{
		"zzira-worker.wasm":    {Data: plain, ModTime: now},
		"zzira-worker.wasm.gz": {Data: encoded.Bytes(), ModTime: now},
		"css/workspace.css":    {Data: plain, ModTime: now},
		"css/workspace.css.gz": {Data: encoded.Bytes(), ModTime: now.Add(-time.Second)},
	}
	handler := staticAssets(http.FS(files))
	for _, tt := range []struct {
		name, path, method, accept, byteRange string
		status                                int
		encoded                               bool
	}{
		{"gzip", "/zzira-worker.wasm", "GET", "br, gzip", "", 200, true},
		{"head", "/zzira-worker.wasm", "HEAD", "gzip", "", 200, true},
		{"identity", "/zzira-worker.wasm", "GET", "br", "", 200, false},
		{"explicit refusal", "/zzira-worker.wasm", "GET", "gzip;q=0, *", "", 200, false},
		{"range", "/zzira-worker.wasm", "GET", "gzip", "bytes=0-5", 206, false},
		{"stale sidecar", "/css/workspace.css", "GET", "gzip", "", 200, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(tt.method, tt.path, nil)
			request.Header.Set("Accept-Encoding", tt.accept)
			request.Header.Set("Range", tt.byteRange)
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			if recorder.Code != tt.status || recorder.Header().Get("Vary") != "Accept-Encoding" {
				t.Fatalf("response = %d, headers %v", recorder.Code, recorder.Header())
			}
			if got := recorder.Header().Get("Content-Encoding") == "gzip"; got != tt.encoded {
				t.Fatalf("gzip = %v, want %v", got, tt.encoded)
			}
			if tt.method == "HEAD" {
				if recorder.Body.Len() != 0 || recorder.Header().Get("Content-Length") == "" {
					t.Fatalf("HEAD body length = %d, headers %v", recorder.Body.Len(), recorder.Header())
				}
				return
			}
			body := recorder.Body.Bytes()
			want := plain
			if tt.encoded {
				if recorder.Header().Get("Content-Type") != "application/wasm" {
					t.Fatal("compressed worker is missing its streaming MIME type")
				}
				reader, err := gzip.NewReader(bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				body, err = io.ReadAll(reader)
				closeErr := reader.Close()
				if err != nil {
					t.Fatal(err)
				}
				if closeErr != nil {
					t.Fatal(closeErr)
				}
			}
			if tt.byteRange != "" {
				want = plain[:6]
			}
			if !bytes.Equal(body, want) {
				t.Fatalf("body = %q, want %q", body, want)
			}
		})
	}
}
