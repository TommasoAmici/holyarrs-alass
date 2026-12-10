package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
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
	raw := []byte(`{"id":77,"event":"library.subtitle","payload":{"movie":{"id":7},"data":{"file_id":12,"language":"it","path":"Movie/Movie.it.srt","score":88}}}`)
	var e eventLine
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatal(err)
	}
	if e.ID != 77 || e.Event != "library.subtitle" || e.Payload.Movie.ID != 7 {
		t.Fatalf("bad event: %+v", e)
	}
	if intField(e.Payload.Data["file_id"]) != 12 || e.Payload.Data["language"] != "it" {
		t.Fatalf("bad data: %+v", e.Payload.Data)
	}
}

func TestFindSubtitleByPath(t *testing.T) {
	srv := newStub(t, `{"files":[{"file_id":12,"subtitles":[
		{"id":34,"file_id":12,"language":"it","relative_path":"Movie/Movie.it.srt"},
		{"id":35,"file_id":12,"language":"it","relative_path":"Movie/Movie.it.forced.srt"}
	]}]}`)
	defer srv.Close()
	a := &app{base: srv.URL, token: "t", client: srv.Client()}
	id, err := a.findSubtitle(context.Background(), 7, 12, "it", "Movie/Movie.it.forced.srt")
	if err != nil || id != 35 {
		t.Fatalf("findSubtitle = %d, %v", id, err)
	}
	if _, err := a.findSubtitle(context.Background(), 7, 12, "en", "Movie/Movie.en.srt"); err == nil {
		t.Fatal("expected an error for a missing language")
	}
}

func TestHandleAppliesSync(t *testing.T) {
	var syncPath, syncBody string
	ha := newRecordingStub(t, func(r string, b []byte) string {
		if r == "/api/v1/titles/7/subtitles" {
			return `{"files":[{"file_id":12,"subtitles":[{"id":34,"file_id":12,"language":"it","relative_path":"Movie/Movie.it.srt"}]}]}`
		}
		syncPath, syncBody = r, string(b)
		return `{}`
	})
	defer ha.Close()
	sa := newRecordingStub(t, func(r string, b []byte) string {
		var in map[string]any
		_ = json.Unmarshal(b, &in)
		if in["path"] != "Movie/Movie.it.srt" || in["name"] != "Movie.it.srt" {
			t.Fatalf("bad align body: %s", b)
		}
		return `{"offset_ms":-750}`
	})
	defer sa.Close()

	a := &app{base: ha.URL, token: "t", sidecar: sa.URL, minShift: 100, maxShift: 60000, maxScore: 0,
		client: ha.Client(), seenIDs: map[int64]bool{}}
	raw := []byte(`{"id":77,"event":"library.subtitle","payload":{"movie":{"id":7},"data":{"file_id":12,"language":"it","path":"Movie/Movie.it.srt","name":"Movie.it.srt","score":88}}}`)
	var e eventLine
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatal(err)
	}
	a.handle(context.Background(), e)
	if syncPath != "/api/v1/subtitles/34/sync" || syncBody != `{"offset_ms":-750}` {
		t.Fatalf("sync = %q %q", syncPath, syncBody)
	}
	// The same event id must not be processed twice.
	syncPath, syncBody = "", ""
	a.handle(context.Background(), e)
	if syncPath != "" {
		t.Fatal("duplicate event was processed")
	}
}

func TestScoreAndShiftLimits(t *testing.T) {
	ha := newRecordingStub(t, func(r string, b []byte) string {
		return `{"files":[{"file_id":12,"subtitles":[{"id":34,"file_id":12,"language":"en","relative_path":"M/M.en.srt"}]}]}`
	})
	defer ha.Close()
	sa := newStub(t, `{"offset_ms":120000}`)
	defer sa.Close()
	a := &app{base: ha.URL, token: "t", sidecar: sa.URL, minShift: 100, maxShift: 60000, maxScore: 50,
		client: ha.Client(), seenIDs: map[int64]bool{}}
	raw := []byte(`{"id":78,"event":"library.subtitle","payload":{"movie":{"id":7},"data":{"file_id":12,"language":"en","path":"M/M.en.srt","score":88}}}`)
	var e eventLine
	_ = json.Unmarshal(raw, &e)
	a.handle(context.Background(), e) // refused by score
	raw = []byte(`{"id":79,"event":"library.subtitle","payload":{"movie":{"id":7},"data":{"file_id":12,"language":"en","path":"M/M.en.srt","score":10}}}`)
	_ = json.Unmarshal(raw, &e)
	a.handle(context.Background(), e) // refused by max shift
}
