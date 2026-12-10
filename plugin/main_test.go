package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func newStub(t *testing.T, body string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, body)
	}))
}

func newRecordingStub(t *testing.T, fn func(path string, body []byte) string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_, _ = io.WriteString(w, fn(r.URL.Path, b))
	}))
}

func TestIntField(t *testing.T) {
	for _, tc := range []struct {
		in   any
		want int64
	}{
		{float64(42), 42},
		{json.Number("17"), 17},
		{"123", 123},
		{"nope", 0},
		{nil, 0},
	} {
		if got := intField(tc.in); got != tc.want {
			t.Fatalf("intField(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestEventLine(t *testing.T) {
	raw := []byte(`{"event":"library.subtitle","payload":{"movie":{"id":7},"data":{"file_id":12,"language":"it","path":"Movie.it.srt"}}}`)
	var e eventLine
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatal(err)
	}
	if e.Event != "library.subtitle" || e.Payload.Movie == nil || e.Payload.Movie.ID != 7 {
		t.Fatalf("bad event: %+v", e)
	}
	if intField(e.Payload.Data["file_id"]) != 12 || e.Payload.Data["language"] != "it" {
		t.Fatalf("bad data: %+v", e.Payload.Data)
	}
}

func TestFindSubtitle(t *testing.T) {
	srv := newStub(t, `{"files":[{"file_id":12,"subtitles":[{"id":34,"file_id":12,"language":"it"}]}]}`)
	defer srv.Close()
	a := &app{base: srv.URL, token: "t", client: srv.Client()}
	id, err := a.findSubtitle(context.Background(), 7, 12, "it")
	if err != nil || id != 34 {
		t.Fatalf("findSubtitle = %d, %v", id, err)
	}
	if _, err := a.findSubtitle(context.Background(), 7, 12, "en"); err == nil {
		t.Fatal("expected an error for a missing language")
	}
}

func TestHandleAppliesSync(t *testing.T) {
	var syncPath, syncBody string
	ha := newRecordingStub(t, func(r string, b []byte) string {
		if r == "/api/v1/titles/7/subtitles" {
			return `{"files":[{"file_id":12,"subtitles":[{"id":34,"file_id":12,"language":"it"}]}]}`
		}
		syncPath, syncBody = r, string(b)
		return `{}`
	})
	defer ha.Close()
	sa := newStub(t, `{"offset_ms":-750}`)
	defer sa.Close()

	a := &app{base: ha.URL, token: "t", sidecar: sa.URL, minShift: 100,
		client: ha.Client(), seen: map[string]time.Time{}}
	var e eventLine
	raw := []byte(`{"event":"library.subtitle","payload":{"movie":{"id":7},"data":{"file_id":12,"language":"it","path":"Movie.it.srt"}}}`)
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatal(err)
	}
	a.handle(context.Background(), e)
	if syncPath != "/api/v1/subtitles/34/sync" {
		t.Fatalf("sync path = %q", syncPath)
	}
	if syncBody != `{"offset_ms":-750}` {
		t.Fatalf("sync body = %q", syncBody)
	}
}
