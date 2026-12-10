package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseStamp(t *testing.T) {
	for _, tc := range []struct {
		line string
		want int64
	}{
		{"00:01:02,500 --> 00:01:05,000", 62500},
		{"00:01:02.500 --> 00:01:05.000", 62500},
		{"Dialogue: 0,0:00:03.25,0:00:05.00,Default,,0,0,0,,Hi", 3250},
	} {
		got, ok := parseStamp(tc.line)
		if !ok || got != tc.want {
			t.Fatalf("parseStamp(%q) = %d, %v; want %d", tc.line, got, ok, tc.want)
		}
	}
	if _, ok := parseStamp("not a cue"); ok {
		t.Fatal("expected no stamp")
	}
}

func TestFirstStampFormats(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"a.srt": "1\n00:00:03,250 --> 00:00:05,000\n",
		"b.vtt": "WEBVTT\n\n00:00:04.500 --> 00:00:06.000\n",
		"c.ass": "[Events]\nDialogue: 0,0:00:06.10,0:00:08.00,Default,,0,0,0,,Hi\n",
	} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		want := map[string]int64{"a.srt": 3250, "b.vtt": 4500, "c.ass": 6100}[name]
		got, err := firstStamp(p)
		if err != nil || got != want {
			t.Fatalf("firstStamp(%s) = %d, %v; want %d", name, got, err, want)
		}
	}
}

func TestVideoForLanguageSuffix(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "Movie.2020.1080p.pt-br.srt")
	video := filepath.Join(dir, "Movie.2020.1080p.mkv")
	for _, p := range []string{sub, video} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := videoFor(sub)
	if err != nil || got != video {
		t.Fatalf("videoFor = %q, %v", got, err)
	}
}

func TestFindByPathAndAmbiguity(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a")
	b := filepath.Join(dir, "b")
	for _, d := range []string{a, b} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "same.en.srt"), []byte("1\n00:00:01,000 --> 00:00:02,000\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "same.mkv"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := &server{roots: []string{dir}}
	if _, _, err := s.find("same.en.srt", ""); err == nil {
		t.Fatal("expected an ambiguity error")
	}
	sub, video, err := s.find("same.en.srt", filepath.Join("b", "same.en.srt"))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(filepath.Dir(sub)) != "b" || filepath.Base(filepath.Dir(video)) != "b" {
		t.Fatalf("wrong match: %s / %s", sub, video)
	}
}
