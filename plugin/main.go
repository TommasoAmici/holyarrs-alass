// Command holyarrs-alass is a HolyArrs plugin that aligns subtitles HolyArrs
// has just saved to their video with alass, then applies the result through
// HolyArrs' own Sync fix route so it can be undone.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type eventLine struct {
	Event   string `json:"event"`
	ID      int64  `json:"id"`
	Payload struct {
		Movie *struct {
			ID int64 `json:"id"`
		} `json:"movie"`
		Show *struct {
			ID int64 `json:"id"`
		} `json:"show"`
		Data map[string]any `json:"data"`
		Test bool           `json:"test"`
	} `json:"payload"`
}

type subtitle struct {
	ID       int64  `json:"id"`
	FileID   int64  `json:"file_id"`
	Language string `json:"language"`
}

type titlesAnswer struct {
	Files []struct {
		FileID    int64      `json:"file_id"`
		Subtitles []subtitle `json:"subtitles"`
	} `json:"files"`
}

type alignAnswer struct {
	OffsetMS int64 `json:"offset_ms"`
}

type app struct {
	base     string
	token    string
	sidecar  string
	minShift int64
	client   *http.Client

	mu   sync.Mutex
	seen map[string]time.Time
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func intField(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	case int:
		return int64(x)
	case int64:
		return x
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n
	}
	return 0
}

func (a *app) call(ctx context.Context, method, path string, body any, out any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(a.base, "/")+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("holyarrs %s: %s: %s", method, resp.Status, strings.TrimSpace(string(data)))
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

// findSubtitle gets the subtitle HolyArrs saved for a file and language.
func (a *app) findSubtitle(ctx context.Context, titleID, fileID int64, language string) (int64, error) {
	if titleID <= 0 || fileID <= 0 || language == "" {
		return 0, fmt.Errorf("event has no title, file or language")
	}
	var ans titlesAnswer
	if err := a.call(ctx, http.MethodGet, fmt.Sprintf("/api/v1/titles/%d/subtitles", titleID), nil, &ans); err != nil {
		return 0, err
	}
	for _, f := range ans.Files {
		if f.FileID != fileID {
			continue
		}
		for _, s := range f.Subtitles {
			if s.Language == language && s.ID > 0 {
				return s.ID, nil
			}
		}
	}
	return 0, fmt.Errorf("no saved %s subtitle for file %d", language, fileID)
}

// align asks the alass sidecar for the constant offset of a subtitle beside
// its video. The sidecar locates the files by name in its mounted media roots.
func (a *app) align(ctx context.Context, name string) (int64, error) {
	var ans alignAnswer
	body := map[string]any{"name": name}
	if a.sidecar == "" {
		return 0, fmt.Errorf("no alass sidecar address is set")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(a.sidecar, "/")+"/v1/align", mustJSON(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("alass sidecar %s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	if err := json.Unmarshal(data, &ans); err != nil {
		return 0, err
	}
	return ans.OffsetMS, nil
}

func mustJSON(v any) io.Reader {
	b, _ := json.Marshal(v)
	return bytes.NewReader(b)
}

func (a *app) recent(key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	for k, at := range a.seen {
		if now.Sub(at) > time.Hour {
			delete(a.seen, k)
		}
	}
	if _, ok := a.seen[key]; ok {
		return true
	}
	a.seen[key] = now
	return false
}

func (a *app) handle(ctx context.Context, line eventLine) {
	if line.Event != "library.subtitle" || line.Payload.Test {
		return
	}
	if line.Payload.Movie == nil && line.Payload.Show == nil {
		return
	}
	titleID := int64(0)
	if line.Payload.Movie != nil {
		titleID = line.Payload.Movie.ID
	} else {
		titleID = line.Payload.Show.ID
	}
	fileID := intField(line.Payload.Data["file_id"])
	language, _ := line.Payload.Data["language"].(string)
	path, _ := line.Payload.Data["path"].(string)
	if path == "" {
		path, _ = line.Payload.Data["subtitle"].(string)
	}
	if titleID <= 0 || fileID <= 0 || language == "" || path == "" {
		return
	}
	key := fmt.Sprintf("%d:%d:%s", titleID, fileID, language)
	if a.recent(key) {
		return
	}

	id, err := a.findSubtitle(ctx, titleID, fileID, language)
	if err != nil {
		log.Printf("subtitle %s: %v", key, err)
		return
	}
	offset, err := a.align(ctx, path)
	if err != nil {
		log.Printf("subtitle %s: alass: %v", key, err)
		return
	}
	// The sidecar returns output first cue minus input first cue: positive
	// when the subtitle must move forward, negative when it must move back.
	shift := offset
	if shift < 0 {
		shift = -shift
	}
	if shift < a.minShift {
		return
	}
	if err := a.call(ctx, http.MethodPost, fmt.Sprintf("/api/v1/subtitles/%d/sync", id),
		map[string]any{"offset_ms": offset}, nil); err != nil {
		log.Printf("subtitle %s: sync: %v", key, err)
		return
	}
	log.Printf("subtitle %s: aligned by %d ms", key, offset)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	minShift, _ := strconv.ParseInt(envOr("HOLYARRS_PLUGIN_SETTING_MIN_SHIFT_MS", "100"), 10, 64)
	a := &app{
		base:     envOr("HOLYARRS_PLUGIN_TARGET", "http://127.0.0.1:6262"),
		token:    os.Getenv("HOLYARRS_PLUGIN_TOKEN"),
		sidecar:  envOr("HOLYARRS_PLUGIN_SETTING_SIDECAR_URL", "http://alass-sidecar:8191"),
		minShift: minShift,
		client:   &http.Client{Timeout: 35 * time.Minute},
		seen:     map[string]time.Time{},
	}

	sem := make(chan struct{}, 2)
	var wg sync.WaitGroup
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 2<<20)
	for scanner.Scan() {
		raw := scanner.Bytes()
		var line eventLine
		if err := json.Unmarshal(raw, &line); err != nil || line.Event == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			a.handle(ctx, line)
		}()
	}
	if err := scanner.Err(); err != nil {
		log.Printf("stdin: %v", err)
	}
	wg.Wait()
}
