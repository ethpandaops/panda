package server

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/operations"
)

func testUploadService() *service {
	log := logrus.New()
	log.SetOutput(io.Discard)

	return &service{log: log, uploads: newUploadStore()}
}

func TestUploadStoreEvictsOldest(t *testing.T) {
	store := newUploadStore()

	first := store.put("first.txt", "text/plain", []byte("a"))
	for i := 0; i < uploadMaxItems; i++ {
		store.put("f.txt", "text/plain", []byte("x"))
	}

	if _, ok := store.get(first); ok {
		t.Fatal("oldest item should have been evicted")
	}

	if len(store.items) != uploadMaxItems {
		t.Fatalf("store size = %d, want %d", len(store.items), uploadMaxItems)
	}
}

func TestUploadStoreEvictsOnTotalBytes(t *testing.T) {
	store := &uploadStore{items: make(map[string]*uploadItem), maxItems: 100, maxTotalBytes: 10}

	first := store.put("a.bin", "application/octet-stream", make([]byte, 6))
	store.put("b.bin", "application/octet-stream", make([]byte, 6))

	if _, ok := store.get(first); ok {
		t.Fatal("oldest item should have been evicted on the total-bytes bound")
	}

	if store.totalBytes > store.maxTotalBytes {
		t.Fatalf("totalBytes = %d, want <= %d", store.totalBytes, store.maxTotalBytes)
	}
}

func TestUploadStoreKeepsItemLargerThanTotalCap(t *testing.T) {
	store := &uploadStore{items: make(map[string]*uploadItem), maxItems: 100, maxTotalBytes: 5}

	id := store.put("big.bin", "application/octet-stream", make([]byte, 9))
	if _, ok := store.get(id); !ok {
		t.Fatal("the only item must be retained even if it exceeds the byte cap")
	}
}

func TestUploadStoreSweepFreesIdlePreviews(t *testing.T) {
	store := newUploadStore()

	stale := store.put("stale.txt", "text/plain", make([]byte, 4))
	fresh := store.put("fresh.txt", "text/plain", make([]byte, 4))
	store.items[stale].lastAccess = time.Now().Add(-2 * uploadTTL)

	store.sweep(time.Now())

	if _, ok := store.items[stale]; ok {
		t.Fatal("idle preview should have been swept")
	}

	if _, ok := store.items[fresh]; !ok {
		t.Fatal("fresh preview must survive the sweep")
	}

	if store.totalBytes != 4 {
		t.Fatalf("totalBytes = %d, want 4", store.totalBytes)
	}
}

func TestUploadStoreGetRefreshesTTL(t *testing.T) {
	store := newUploadStore()

	id := store.put("kept.txt", "text/plain", make([]byte, 4))
	store.items[id].lastAccess = time.Now().Add(-2 * uploadTTL)

	if _, ok := store.get(id); !ok {
		t.Fatal("item should still be present before the sweep")
	}

	store.sweep(time.Now())

	if _, ok := store.items[id]; !ok {
		t.Fatal("recently accessed preview must survive the sweep")
	}
}

func TestUploadsCreateStoresContentPrivately(t *testing.T) {
	svc := testUploadService()

	stored, err := svc.uploadsCreate(operatorContext(), operations.UploadsCreateArgs{Name: "report.html", Content: "<h1>hi</h1>"})
	if err != nil {
		t.Fatalf("uploads.create: %v", err)
	}

	if !strings.HasPrefix(stored.PreviewPath, "/u/") || stored.Next == "" {
		t.Fatalf("uploads.create = %+v, want a preview path and what to do next", stored)
	}

	if len(svc.uploads.items) != 1 {
		t.Fatalf("store size = %d, want 1", len(svc.uploads.items))
	}
}

func TestUploadsCreateRejectsEmptyContent(t *testing.T) {
	svc := testUploadService()

	_, err := svc.uploadsCreate(operatorContext(), operations.UploadsCreateArgs{Name: "x.txt", Encoding: "base64"})

	var failed *operations.Error
	if !errors.As(err, &failed) || failed.Status != http.StatusBadRequest {
		t.Fatalf("uploads.create with empty content = %v, want 400", err)
	}
}

func TestServeRawHeaders(t *testing.T) {
	const htmlCSP = "sandbox allow-scripts allow-downloads; connect-src 'none'; form-action 'none'"

	cases := []struct {
		name, contentType, wantCSP, wantDisposition string
	}{
		{"page.html", "text/html; charset=utf-8", htmlCSP + "; frame-ancestors 'self'", ""},
		{"pic.svg", "image/svg+xml", "sandbox; frame-ancestors 'self'", "attachment; filename=pic.svg"},
		{"report.rdf", "application/rdf+xml", "sandbox; frame-ancestors 'self'", "attachment; filename=report.rdf"},
		{"data.xml", "text/xml; charset=utf-8", "sandbox; frame-ancestors 'self'", ""},
		{"data.xml", "application/xml", "sandbox; frame-ancestors 'self'", "attachment; filename=data.xml"},
		{"blob.xyz", uploadContentType("blob.xyz"), "sandbox; frame-ancestors 'self'", "attachment; filename=blob.xyz"},
		{"chart.png", "image/png", "sandbox; frame-ancestors 'self'", ""},
		{"notes.txt", "text/plain", "sandbox; frame-ancestors 'self'", ""},
		{"doc.pdf", "application/pdf", "frame-ancestors 'self'", ""},
	}

	svc := testUploadService()
	r := chi.NewRouter()
	r.Get("/u/{id}/raw", svc.handleUploadServeRaw)

	for _, tc := range cases {
		id := svc.uploads.put(tc.name, tc.contentType, []byte("<script>alert(1)</script>"))

		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, asOperatorRequest(httptest.NewRequest(http.MethodGet, "/u/"+id+"/raw", nil)))

		if rec.Code != http.StatusOK {
			t.Fatalf("%s (%s): status = %d, want 200", tc.name, tc.contentType, rec.Code)
		}

		if got := rec.Header().Get("Content-Type"); got != tc.contentType {
			t.Errorf("%s (%s): Content-Type = %q", tc.name, tc.contentType, got)
		}

		if got := rec.Header().Get("Content-Security-Policy"); got != tc.wantCSP {
			t.Errorf("%s (%s): CSP = %q, want %q", tc.name, tc.contentType, got, tc.wantCSP)
		}

		if got := rec.Header().Get("Content-Disposition"); got != tc.wantDisposition {
			t.Errorf("%s (%s): Content-Disposition = %q, want %q", tc.name, tc.contentType, got, tc.wantDisposition)
		}

		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s (%s): nosniff header = %q", tc.name, tc.contentType, got)
		}
	}
}

func TestPublishRequiresID(t *testing.T) {
	svc := testUploadService()

	rec := httptest.NewRecorder()
	svc.handleUploadPublish(rec, httptest.NewRequest(http.MethodPost, "/api/v1/uploads/publish", strings.NewReader(`{}`)))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestPublishUnknownID(t *testing.T) {
	svc := testUploadService()

	rec := httptest.NewRecorder()
	svc.handleUploadPublish(rec, httptest.NewRequest(http.MethodPost, "/api/v1/uploads/publish", strings.NewReader(`{"id":"nope"}`)))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestDisableUploadsGatesAllRoutes(t *testing.T) {
	svc := testUploadService()
	off := false
	svc.cfg.Uploads = &off

	svc.mcpServer = svc.newAgentMCPServer()

	r := svc.trustedHandler()

	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodPost, "/api/v1/uploads/publish", strings.NewReader(`{"id":"x"}`)),
		httptest.NewRequest(http.MethodDelete, "/api/v1/uploads/published?key=panda/uploads/x", nil),
	} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s: status = %d, want 403", req.Method, req.URL.Path, rec.Code)
		}

		if !strings.Contains(rec.Body.String(), "server.uploads") {
			t.Errorf("%s: body should name the config knob: %s", req.URL.Path, rec.Body.String())
		}
	}

	_, err := svc.uploadsCreate(operatorContext(), operations.UploadsCreateArgs{Name: "x.txt", Content: "hi"})

	var failed *operations.Error
	if !errors.As(err, &failed) || failed.Status != http.StatusForbidden || !strings.Contains(failed.Error(), "server.uploads") {
		t.Errorf("uploads.create with uploads off = %v, want 403 naming the config knob", err)
	}
}
