package mjclient

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/ehmo/mj/internal/mjapi"
)

type captureConn struct {
	mu   sync.Mutex
	reqs []FetchReq
	body []byte
}

func (c *captureConn) Fetch(ctx context.Context, req FetchReq) (FetchRes, error) {
	c.mu.Lock()
	c.reqs = append(c.reqs, req)
	c.mu.Unlock()
	return FetchRes{StatusCode: http.StatusOK, Body: c.body}, nil
}

func (c *captureConn) Eval(ctx context.Context, expr string, args ...any) (json.RawMessage, error) {
	return json.RawMessage("null"), nil
}

func (c *captureConn) Close() error { return nil }

func TestSubmitOneEnvelope(t *testing.T) {
	resp := `{"success":[{"job_id":"786ca9a7-380f-49bf-a3af-877d3ce97b1e",
		"prompt":"a red apple --ar 16:9","is_queued":false,"softban":false,
		"event_type":"diffusion","job_type":"v7_diffusion",
		"flags":{"mode":"relax","visibility":"public"},
		"meta":{"height":896,"width":1344,"batch_size":4,"parent_id":null,"parent_grid":null}}],"failure":[]}`
	conn := &captureConn{body: []byte(resp)}
	c := authedClient(conn, 0)
	c.acct = &mjapi.Account{UserID: "u", CanRelax: true}

	job, err := c.Imagine(context.Background(), ImagineReq{
		Prompt: "a red apple",
		Params: mjapi.Params{AR: "16:9"},
		Mode:   mjapi.ModeRelax,
	})
	if err != nil {
		t.Fatalf("Imagine: %v", err)
	}
	if job.ID != "786ca9a7-380f-49bf-a3af-877d3ce97b1e" {
		t.Fatalf("job.ID = %q", job.ID)
	}
	if len(conn.reqs) != 1 {
		t.Fatalf("want 1 request, got %d", len(conn.reqs))
	}
	req := conn.reqs[0]
	if req.Method != http.MethodPost || !strings.HasSuffix(req.URL, "/api/submit-jobs") {
		t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
	}

	var got map[string]any
	if err := json.Unmarshal(req.Body, &got); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	if v, ok := got["projectId"]; !ok || v != nil {
		t.Errorf("projectId = (%v, ok=%v), want (nil, true)", v, ok)
	}
	if got["channelId"] != "singleplayer_u" {
		t.Errorf("channelId = %v, want singleplayer_u", got["channelId"])
	}
	if got["t"] != "imagine" {
		t.Errorf("t = %v, want imagine", got["t"])
	}
	fMap, ok := got["f"].(map[string]any)
	if !ok {
		t.Fatalf("f missing or wrong type: %T", got["f"])
	}
	if fMap["mode"] != "relaxed" || fMap["private"] != false {
		t.Errorf("f = %v, want mode=relaxed private=false", fMap)
	}
	meta, ok := got["metadata"].(map[string]any)
	if !ok {
		t.Fatalf("metadata missing or wrong type: %T", got["metadata"])
	}
	wantZeroKeys := []string{"imagePrompts", "imageReferences", "characterReferences", "depthReferences"}
	for _, k := range wantZeroKeys {
		if val, exists := meta[k]; !exists || val != float64(0) {
			t.Errorf("metadata[%q] = (%v, exists=%v), want 0", k, val, exists)
		}
	}
	for _, k := range []string{"isMobile", "lightboxOpen"} {
		if val, exists := meta[k]; !exists || val != nil {
			t.Errorf("metadata[%q] = (%v, exists=%v), want nil", k, val, exists)
		}
	}
}

func TestStatusRequestBody(t *testing.T) {
	resp := `[{"id":"job-1","job_type":"v7_diffusion","event_type":"diffusion",
		"full_command":"a cat","width":1024,"height":1024,"batch_size":4,
		"current_status":"completed"}]`
	conn := &captureConn{body: []byte(resp)}
	c := authedClient(conn, 0)

	jobs, err := c.Status(context.Background(), "job-1", "job-2")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if len(jobs) != 1 || jobs[0].ID != "job-1" {
		t.Fatalf("unexpected jobs: %+v", jobs)
	}
	if len(conn.reqs) != 1 {
		t.Fatalf("want 1 request, got %d", len(conn.reqs))
	}
	req := conn.reqs[0]
	if req.Method != http.MethodPost || !strings.HasSuffix(req.URL, "/api/job-status") {
		t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
	}

	var got map[string]any
	if err := json.Unmarshal(req.Body, &got); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	if got["_frontend_source"] != "useJobQuery_useCompletedJobQuery" {
		t.Errorf("_frontend_source = %v, want useJobQuery_useCompletedJobQuery", got["_frontend_source"])
	}
	ids, ok := got["jobIds"].([]any)
	if !ok || len(ids) != 2 || ids[0] != "job-1" || ids[1] != "job-2" {
		t.Errorf("jobIds = %v, want [job-1 job-2]", got["jobIds"])
	}
}
