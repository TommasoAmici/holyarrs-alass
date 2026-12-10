// Command alass-sidecar exposes alass over HTTP for the HolyArrs alass plugin.
// It locates a subtitle and its video in the mounted media roots, aligns the
// subtitle with --no-split, and reports the constant offset in milliseconds.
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
	Path string `json:"path,omitempty"`
}

type alignResponse struct {
	OffsetMS int64  `json:"offset_ms"`
	Name     string `json:"name,omitempty"`
	Video    string `json:"video,omitempty"`
}

var (
	cueTime = regexp.MustCompile(`(\d{1,2}):(\d{2}):(\d{2})[.,](\d{2,3})\s*-->`)
	assTime = regexp.MustCompile(`Dialogue:\s*[^,]*,\s*(\d{1,2}:\d{2}:\d{2}\.\d{2}),`)
)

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

func stampMS(h, m, s, frac string) int64 {
	hh, _ := strconv.ParseInt(h, 10, 64)
	mm, _ := strconv.ParseInt(m, 10, 64)
	ss, _ := strconv.ParseInt(s, 10, 64)
	f, _ := strconv.ParseInt(frac, 10, 64)
	if len(frac) == 2 { // ASS/SSA centiseconds
		f *= 10
	}
	return ((hh*60+mm)*60+ss)*1000 + f
}

func parseStamp(s string) (int64, bool) {
	if m := cueTime.FindStringSubmatch(s); m != nil {
		return stampMS(m[1], m[2], m[3], m[4]), true
	}
	if m := assTime.FindStringSubmatch(s); m != nil {
		parts := strings.Split(strings.TrimSpace(m[1]), ":")
		if len(parts) == 3 {
			return stampMS(parts[0], parts[1], parts[2][:2], parts[2][3:]), true
		}
	}
	return 0, false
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

var subExts = map[string]bool{".srt": true, ".vtt": true, ".ass": true, ".ssa": true, ".sub": true, ".idx": true}
var videoExts = map[string]bool{".mkv": true, ".mp4": true, ".avi": true, ".mov": true, ".ts": true, ".m4v": true, ".webm": true}

func stripExt(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if subExts[ext] || videoExts[ext] {
		return strings.TrimSuffix(name, ext)
	}
	return name
}

// videoFor finds the video whose name is the start of the subtitle's name,
// so every language/tag suffix works (.pt-br, .en.sdh, .forced ...).
func videoFor(subtitle string) (string, error) {
	dir := filepath.Dir(subtitle)
	subBase := stripExt(filepath.Base(subtitle))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if e.IsDir() || !videoExts[strings.ToLower(filepath.Ext(e.Name()))] {
			continue
		}
		vidBase := stripExt(e.Name())
		if strings.EqualFold(subBase, vidBase) {
			return filepath.Join(dir, e.Name()), nil
		}
		if len(subBase) > len(vidBase) && strings.EqualFold(subBase[:len(vidBase)], vidBase) {
			next := subBase[len(vidBase)]
			if next == '.' || next == '_' || next == '-' || next == ' ' {
				return filepath.Join(dir, e.Name()), nil
			}
		}
	}
	return "", fmt.Errorf("no video beside %s", filepath.Base(subtitle))
}

// find resolves the subtitle by its path under a media root when one is
// given. Without a path it falls back to a name search, refusing ambiguous
// matches.
func (s *server) find(name, relPath string) (subtitle, video string, err error) {
	if relPath != "" {
		p := filepath.Clean(strings.TrimSpace(relPath))
		if filepath.IsAbs(p) || strings.HasPrefix(p, "..") {
			return "", "", fmt.Errorf("subtitle path must be relative to a media root")
		}
		for _, root := range s.roots {
			candidate := filepath.Join(root, p)
			if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
				subtitle = candidate
				break
			}
		}
	}
	if subtitle == "" {
		want := filepath.Base(name)
		var found []string
		for _, root := range s.roots {
			_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
				if walkErr != nil || d.IsDir() {
					return nil
				}
				if strings.EqualFold(filepath.Base(path), want) {
					found = append(found, path)
				}
				return nil
			})
		}
		if len(found) == 0 {
			return "", "", fmt.Errorf("%s not found under the mounted media folders", want)
		}
		if len(found) > 1 {
			return "", "", fmt.Errorf("%s matches %d files; send its path", want, len(found))
		}
		subtitle = found[0]
	}
	video, err = videoFor(subtitle)
	if err != nil {
		return "", "", err
	}
	return subtitle, video, nil
}

func (s *server) align(ctx context.Context, name, relPath string) (alignResponse, error) {
	var out alignResponse
	sub, video, err := s.find(name, relPath)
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
	cmd := exec.CommandContext(runCtx, s.bin, video, sub, tmpPath, "--no-split")
	if raw, err := cmd.CombinedOutput(); err != nil {
		text := strings.TrimSpace(string(raw))
		if len(text) > 400 {
			text = text[:400]
		}
		return out, fmt.Errorf("alass: %v: %s", err, text)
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
		ans, err := s.align(r.Context(), in.Name, in.Path)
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
	timeout, err := time.ParseDuration(envOr("ALASS_TIMEOUT", "30m"))
	if err != nil {
		log.Fatal(err)
	}
	s := &server{roots: roots, bin: envOr("ALASS_BIN", "alass-cli"), timeout: timeout}
	addr := envOr("ALASS_ADDR", ":8191")
	log.Printf("alass sidecar on %s, media roots %v, binary %s", addr, roots, s.bin)
	log.Fatal(http.ListenAndServe(addr, s))
}
