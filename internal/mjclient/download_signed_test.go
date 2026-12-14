package mjclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ehmo/mj/internal/mjapi"
)

type signedCDNConn struct {
	mu           sync.Mutex
	signedCalls  int
	unsignedURLs []string
	signedURLs   []string
	cells        map[string][]byte
}

func (s *signedCDNConn) Fetch(ctx context.Context, req FetchReq) (FetchRes, error) {
	if req.Method == http.MethodPost && strings.HasSuffix(req.URL, "/api/signed-cdn-urls") {
		s.mu.Lock()
		s.signedCalls++
		s.mu.Unlock()
		var body struct {
			Jobs []struct {
				ID      string `json:"id"`
				Indices []int  `json:"indices"`
			} `json:"jobs"`
			FrontendSource string `json:"_frontend_source"`
		}
		if err := json.Unmarshal(req.Body, &body); err != nil {
			return FetchRes{StatusCode: 400, Body: []byte(`{"error":"bad json"}`)}, nil
		}
		if body.FrontendSource != "saveWithPrompt_challenge_recovery" || len(body.Jobs) != 1 {
			return FetchRes{StatusCode: 400, Body: []byte(`{"error":"missing _frontend_source"}`)}, nil
		}
		id := body.Jobs[0].ID
		type entry struct {
			Index int    `json:"index"`
			URL   string `json:"url"`
		}
		var urls []entry
		for _, idx := range body.Jobs[0].Indices {
			urls = append(urls, entry{
				Index: idx,
				URL:   "https://cdn.midjourney.com/" + id + "/0_" + string(rune('0'+idx)) + ".png?verify=secret-tok",
			})
		}
		out, _ := json.Marshal(map[string]any{id: map[string]any{"urls": urls}})
		return FetchRes{StatusCode: 200, Body: out}, nil
	}
	return FetchRes{StatusCode: 404}, nil
}

func (s *signedCDNConn) Eval(ctx context.Context, expr string, args ...any) (json.RawMessage, error) {
	m := args[0].(map[string]any)
	u := m["url"].(string)
	s.mu.Lock()
	if strings.Contains(u, "?verify=") {
		s.signedURLs = append(s.signedURLs, u)
	} else {
		s.unsignedURLs = append(s.unsignedURLs, u)
	}
	s.mu.Unlock()

	if !strings.Contains(u, "?verify=secret-tok") {
		res, _ := json.Marshal(map[string]any{"status": 403, "b64": "", "error": "status 403"})
		return res, nil
	}
	for suffix, data := range s.cells {
		if strings.Contains(u, suffix) {
			res, _ := json.Marshal(map[string]any{
				"status": 200,
				"b64":    base64.StdEncoding.EncodeToString(data),
				"error":  "",
			})
			return res, nil
		}
	}
	res, _ := json.Marshal(map[string]any{"status": 404, "b64": "", "error": "status 404"})
	return res, nil
}

func (s *signedCDNConn) Close() error { return nil }

func makeTestPNG(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSignedCDNURLsFallbackCell(t *testing.T) {
	cell0 := makeTestPNG(t, color.RGBA{R: 255, A: 255})
	conn := &signedCDNConn{
		cells: map[string][]byte{"/0_0.png": cell0},
	}
	c := authedClient(conn, 0)
	dir := t.TempDir()
	job := mjapi.Job{ID: "job-cell", BatchSize: 1}

	paths, err := c.DownloadOpts(context.Background(), job, dir, SelCells, mjapi.AssetOpts{Format: "webp"})
	if err != nil {
		t.Fatalf("DownloadOpts: %v", err)
	}
	if len(paths) != 1 {
		t.Fatalf("want 1 path, got %v", paths)
	}
	if filepath.Base(paths[0]) != "job-cell_0.png" {
		t.Errorf("filename = %q, want job-cell_0.png", filepath.Base(paths[0]))
	}
	got, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, cell0) {
		t.Errorf("downloaded bytes differ from expected PNG")
	}
	if conn.signedCalls != 1 {
		t.Errorf("signedCalls = %d, want 1", conn.signedCalls)
	}
}

func TestSignedCDNURLsFallbackGrid(t *testing.T) {
	conn := &signedCDNConn{
		cells: map[string][]byte{
			"/0_0.png": makeTestPNG(t, color.RGBA{R: 255, A: 255}),
			"/0_1.png": makeTestPNG(t, color.RGBA{G: 255, A: 255}),
			"/0_2.png": makeTestPNG(t, color.RGBA{B: 255, A: 255}),
			"/0_3.png": makeTestPNG(t, color.RGBA{R: 255, G: 255, A: 255}),
		},
	}
	c := authedClient(conn, 0)
	dir := t.TempDir()
	job := mjapi.Job{ID: "job-grid", BatchSize: 4}

	paths, err := c.DownloadOpts(context.Background(), job, dir, SelGrid, mjapi.AssetOpts{Format: "webp"})
	if err != nil {
		t.Fatalf("DownloadOpts: %v", err)
	}
	if len(paths) != 1 || filepath.Base(paths[0]) != "job-grid_grid.png" {
		t.Fatalf("paths = %v, want [job-grid_grid.png]", paths)
	}
	raw, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode grid png: %v", err)
	}
	if img.Bounds().Dx() != 4 || img.Bounds().Dy() != 4 {
		t.Errorf("grid size = %dx%d, want 4x4", img.Bounds().Dx(), img.Bounds().Dy())
	}
	if conn.signedCalls != 1 {
		t.Errorf("signedCalls = %d, want 1", conn.signedCalls)
	}
}

func TestBrowserGetRedactsQuery(t *testing.T) {
	conn := &signedCDNConn{}
	c := authedClient(conn, 0)
	_, _, err := c.browserGet(context.Background(), "https://cdn.midjourney.com/x/0_0.png?verify=topsecret")
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "topsecret") {
		t.Errorf("error leaked signed query token: %v", err)
	}
}
