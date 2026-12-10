package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseStamp(t *testing.T) {
	got, ok := parseStamp("00:01:02,500 --> 00:01:05,000")
	if !ok || got != 62500 {
		t.Fatalf("parseStamp = %d, %v", got, ok)
	}
	if _, ok := parseStamp("not a cue"); ok {
		t.Fatal("expected no stamp")
	}
}

func TestFirstStamp(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x.srt")
	if err := os.WriteFile(p, []byte("1\n00:00:03,250 --> 00:00:05,000\nHi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := firstStamp(p)
	if err != nil || got != 3250 {
		t.Fatalf("firstStamp = %d, %v", got, err)
	}
}

func TestFind(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Movie.2020.1080p.it.srt"), []byte("1\n00:00:01,000 --> 00:00:02,000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Movie.2020.1080p.mkv"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		t.Logf("entry %q base=%q", e.Name(), baseName(e.Name()))
	}
	s := &server{roots: []string{dir}}
	sub, video, err := s.find("Movie.2020.1080p.it.srt")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(sub) != "Movie.2020.1080p.it.srt" || filepath.Base(video) != "Movie.2020.1080p.mkv" {
		t.Fatalf("found %q and %q", sub, video)
	}
}
