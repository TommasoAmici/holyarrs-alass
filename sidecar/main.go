// Command alass-sidecar exposes alass over HTTP for the HolyArrs alass plugin.
// It finds a subtitle and its video in the mounted media roots, aligns the
// subtitle with --no-splits, and reports the constant offset in milliseconds.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type alignRequest struct {
	Name string `json:"name"`
}

type alignResponse struct {
	OffsetMS int64  `json:"offset_ms"`
	Name     string `json:"name,omitempty"`
	Video    string `json:"video,omitempty"`
}

var firstTime = regexp.MustCompile(`(\d{2}):(\d{2}):(\d{2}),(\d{3})\s*-->`)

type server struct {
	roots   []string
	bin     string
	timeout time.Duration
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func parseStamp(s string) (int64, bool) {
	m := firstTime.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	h, _ := strconv.ParseInt(m[1], 10, 64)
	min, _ := strconv.ParseInt(m[2], 10, 64)
	sec, _ := strconv.ParseInt(m[3], 10, 64)
	ms, _ := strconv.ParseInt(m[4], 10, 64)
	return ((h*60+min)*60+sec)*1000 + ms, true
}

func firstStamp(path string) (int64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if stamp, ok := parseStamp(line); ok {
			return stamp, nil
		}
	}
	return 0, fmt.Errorf("no timestamp in %s", filepath.Base(path))
}

func baseName(name string) string {
	b := filepath.Base(name)
	ext := strings.ToLower(filepath.Ext(b))
	switch ext {
	case ".srt", ".ass", ".ssa", ".sub", ".idx", ".mkv", ".mp4", ".avi", ".mov", ".ts", ".m4v", ".webm":
		b = strings.TrimSuffix(b, ext)
	}
	for _, suffix := range []string{".hi", ".cc", ".sdh", ".forced", ".en", ".it", ".fr", ".de", ".es"} {
		b = strings.TrimSuffix(b, suffix)
	}
	return b
}

func (s *server) find(name string) (subtitle, video string, err error) {
	want := filepath.Base(name)
	for _, root := range s.roots {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || subtitle != "" || d.IsDir() {
				return nil
			}
			if strings.EqualFold(filepath.Base(path), want) {
				subtitle = path
			}
			return nil
		})
		if subtitle == "" {
			continue
		}
		dir, base := filepath.Dir(subtitle), baseName(want)
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			b := e.Name()
			ext := strings.ToLower(filepath.Ext(b))
			switch ext {
			case ".mkv", ".mp4", ".avi", ".mov", ".ts", ".m4v", ".webm":
				if strings.EqualFold(baseName(b), base) {
					video = filepath.Join(dir, b)
					return subtitle, video, nil
				}
			}
		}
		return "", "", fmt.Errorf("no video beside %s", want)
	}
	if subtitle == "" {
		return "", "", fmt.Errorf("%s not found under the mounted media folders", want)
	}
	return "", "", fmt.Errorf("no video beside %s", want)
}

func (s *server) align(ctx context.Context, name string) (alignResponse, error) {
	var out alignResponse
	sub, video, err := s.find(name)
	if err != nil {
		return out, err
	}
	before, err := firstStamp(sub)
	if err != nil {
		return out, err
	}
	tmp, err := os.CreateTemp("", "alass-*.srt")
	if err != nil {
		return out, err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)

	runCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, s.bin, video, sub, tmpPath, "--no-splits")
	if raw, err := cmd.CombinedOutput(); err != nil {
		return out, fmt.Errorf("alass: %v: %s", err, strings.TrimSpace(string(raw))[:min(400, len(raw))])
	}
	after, err := firstStamp(tmpPath)
	if err != nil {
		return out, err
	}
	out.OffsetMS = after - before
	out.Name = filepath.Base(sub)
	out.Video = filepath.Base(video)
	return out, nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/health":
		_, _ = io.WriteString(w, `{"ok":true}`)
	case r.URL.Path == "/v1/align" && r.Method == http.MethodPost:
		var in alignRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil || strings.TrimSpace(in.Name) == "" {
			http.Error(w, `{"error":"send {\"name\":\"Movie.en.srt\"}"}`, http.StatusBadRequest)
			return
		}
		ans, err := s.align(r.Context(), in.Name)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ans)
	default:
		http.NotFound(w, r)
	}
}

func main() {
	roots := []string{}
	for _, p := range strings.Split(envOr("ALASS_MEDIA_ROOTS", "/media"), ",") {
		if p = strings.TrimSpace(p); p != "" {
			roots = append(roots, p)
		}
	}
	timeout, err := time.ParseDuration(envOr("ALASS_TIMEOUT", "10m"))
	if err != nil {
		log.Fatal(err)
	}
	s := &server{roots: roots, bin: envOr("ALASS_BIN", "alass-cli"), timeout: timeout}
	addr := envOr("ALASS_ADDR", ":8191")
	log.Printf("alass sidecar on %s, media roots %v, binary %s", addr, roots, s.bin)
	log.Fatal(http.ListenAndServe(addr, s))
}
