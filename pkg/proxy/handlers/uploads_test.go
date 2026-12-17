package handlers

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
)

func testUploadsHandler(t *testing.T) *UploadsHandler {
	t.Helper()

	log := logrus.New()
	log.SetOutput(io.Discard)

	h, err := NewUploadsHandler(log, UploadsConfig{
		Bucket:        "test-bucket",
		KeyPrefix:     "uploads/",
		PublicBaseURL: "https://data.example.io",
		Endpoint:      "https://acct.r2.cloudflarestorage.com",
		AccessKeyID:   "key",
		SecretKey:     "secret",
	})
	if err != nil {
		t.Fatalf("NewUploadsHandler: %v", err)
	}

	return h
}

func TestNewUploadsHandlerRequiresCoreFields(t *testing.T) {
	log := logrus.New()
	log.SetOutput(io.Discard)

	if _, err := NewUploadsHandler(log, UploadsConfig{Endpoint: "x", PublicBaseURL: "y"}); err == nil {
		t.Fatal("expected error when bucket is missing")
	}
}

func TestUploadsHandlerRejectsUnknownMethod(t *testing.T) {
	h := testUploadsHandler(t)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/uploads", nil))

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
	}
}

func TestUploadsHandlerDeleteRequiresKey(t *testing.T) {
	h := testUploadsHandler(t)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/uploads", nil))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestUploadsHandlerDeleteRejectsKeyOutsidePrefix(t *testing.T) {
	h := testUploadsHandler(t)

	for _, key := range []string{"other/file.html", "uploads/../secrets.txt", "/uploads/x"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/uploads?key="+key, nil))

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("key %q: status = %d, want 400", key, rec.Code)
		}
	}
}

func TestUploadsHandlerRejectsEmptyBody(t *testing.T) {
	h := testUploadsHandler(t)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/uploads?name=x.txt", strings.NewReader("")))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

func TestSanitizeUploadName(t *testing.T) {
	cases := map[string]string{
		"report.md":                       "report.md",
		"../../etc/passwd":                "passwd",
		"my chart (final).png":            "my_chart__final_.png",
		"":                                "file",
		".":                               "file",
		"..":                              "file",
		"/":                               "file",
		"a/b/c.txt":                       "c.txt",
		"...":                             "file",
		"héllo.png":                       "h_llo.png",
		strings.Repeat("x", 200) + ".png": strings.Repeat("x", 124) + ".png",
	}

	for in, want := range cases {
		if got := sanitizeUploadName(in); got != want {
			t.Errorf("sanitizeUploadName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestInlineSafe(t *testing.T) {
	inline := []string{"image/png", "image/jpeg", "application/pdf", "text/plain; charset=utf-8", "video/mp4"}
	forced := []string{"text/html", "image/svg+xml", "application/xhtml+xml", "text/javascript", "application/octet-stream"}

	for _, ct := range inline {
		if !inlineSafe(ct) {
			t.Errorf("inlineSafe(%q) = false, want true", ct)
		}
	}

	for _, ct := range forced {
		if inlineSafe(ct) {
			t.Errorf("inlineSafe(%q) = true, want false", ct)
		}
	}
}

func TestForceDownload(t *testing.T) {
	off := &UploadsHandler{cfg: UploadsConfig{RenderHTML: false}}
	on := &UploadsHandler{cfg: UploadsConfig{RenderHTML: true}}

	// Inline-safe types never download, regardless of RenderHTML.
	for _, ct := range []string{"image/png", "application/pdf", "text/plain"} {
		if off.forceDownload(ct) || on.forceDownload(ct) {
			t.Errorf("forceDownload(%q) = true, want false", ct)
		}
	}

	// HTML downloads by default and renders inline only when RenderHTML is on.
	for _, ct := range []string{"text/html", "text/html; charset=utf-8"} {
		if !off.forceDownload(ct) {
			t.Errorf("forceDownload(%q) with RenderHTML off = false, want true", ct)
		}
		if on.forceDownload(ct) {
			t.Errorf("forceDownload(%q) with RenderHTML on = true, want false", ct)
		}
	}

	// SVG and other scriptable markup stay download-only even with RenderHTML on.
	for _, ct := range []string{"image/svg+xml", "text/javascript", "application/xhtml+xml"} {
		if !on.forceDownload(ct) {
			t.Errorf("forceDownload(%q) with RenderHTML on = false, want true", ct)
		}
	}
}

func TestDestinationForVisibility(t *testing.T) {
	h := testUploadsHandler(t)

	prefix, base, err := h.destinationFor("")
	if err != nil || prefix != "uploads/" || base != "https://data.example.io" {
		t.Fatalf("default: (%q, %q, %v)", prefix, base, err)
	}

	// Team unconfigured → explicit refusal, not a silent public publish.
	if _, _, err := h.destinationFor("team"); err == nil {
		t.Fatal("team visibility must fail when team config is absent")
	}

	if _, _, err := h.destinationFor("everyone"); err == nil {
		t.Fatal("unknown visibility must fail")
	}

	h.cfg.TeamKeyPrefix, h.cfg.TeamBaseURL = "team/", "https://notes.example.io"

	prefix, base, err = h.destinationFor("team")
	if err != nil || prefix != "team/" || base != "https://notes.example.io" {
		t.Fatalf("team: (%q, %q, %v)", prefix, base, err)
	}
}

func TestDeletableKeyCoversBothPrefixes(t *testing.T) {
	h := testUploadsHandler(t)
	h.cfg.TeamKeyPrefix = "team/"

	for key, want := range map[string]bool{
		"uploads/ab/x.html": true,
		"team/ab/x.html":    true,
		"other/x.html":      false,
		"uploads/../secret": false,
		"":                  false,
	} {
		if got := h.deletableKey(key); got != want {
			t.Errorf("deletableKey(%q) = %v, want %v", key, got, want)
		}
	}
}

// fakeS3 is a minimal path-style S3 backend: enough of HEAD/PUT/DELETE for the
// uploads handler, keeping only each object's x-amz-meta-* headers and size.
// beforePut, when set, runs once ahead of the next PUT to stage a concurrent
// writer.
type fakeS3 struct {
	mu        sync.Mutex
	objects   map[string]http.Header
	puts      int
	beforePut func(objects map[string]http.Header, path string)
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if _, ok := r.URL.Query()["location"]; ok {
		_, _ = io.WriteString(w, `<LocationConstraint>us-east-1</LocationConstraint>`)
		return
	}

	switch r.Method {
	case http.MethodHead:
		meta, ok := f.objects[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		for k, v := range meta {
			w.Header()[k] = v
		}
		w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
		w.Header().Set("ETag", `"etag"`)
	case http.MethodPut:
		f.puts++
		_, _ = io.Copy(io.Discard, r.Body)
		size := r.ContentLength
		if decoded := r.Header.Get("X-Amz-Decoded-Content-Length"); decoded != "" {
			size, _ = strconv.ParseInt(decoded, 10, 64)
		}
		if f.beforePut != nil {
			f.beforePut(f.objects, r.URL.Path)
			f.beforePut = nil
		}
		if _, exists := f.objects[r.URL.Path]; exists && r.Header.Get("If-None-Match") == "*" {
			w.WriteHeader(http.StatusPreconditionFailed)
			_, _ = io.WriteString(w, `<Error><Code>PreconditionFailed</Code><Message>At least one of the pre-conditions you specified did not hold</Message></Error>`)
			return
		}
		meta := http.Header{"Content-Length": {strconv.FormatInt(size, 10)}}
		for k, v := range r.Header {
			if strings.HasPrefix(k, "X-Amz-Meta-") {
				meta[k] = v
			}
		}
		f.objects[r.URL.Path] = meta
		w.Header().Set("ETag", `"etag"`)
	case http.MethodDelete:
		delete(f.objects, r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	}
}

func fakeS3UploadsHandler(t *testing.T) (*UploadsHandler, *fakeS3) {
	t.Helper()

	backend := &fakeS3{objects: map[string]http.Header{}}
	srv := httptest.NewServer(backend)
	t.Cleanup(srv.Close)

	log := logrus.New()
	log.SetOutput(io.Discard)

	h, err := NewUploadsHandler(log, UploadsConfig{
		Bucket:        "test-bucket",
		KeyPrefix:     "uploads/",
		PublicBaseURL: "https://data.example.io",
		Endpoint:      srv.URL,
		AccessKeyID:   "key",
		SecretKey:     "secret",
	})
	if err != nil {
		t.Fatalf("NewUploadsHandler: %v", err)
	}

	return h, backend
}

func uploadAs(t *testing.T, h *UploadsHandler, who, body string) string {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, "/uploads?name=report.html", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req.WithContext(WithUploader(req.Context(), who)))

	if rec.Code != http.StatusOK {
		t.Fatalf("upload as %q: status = %d, body = %s", who, rec.Code, rec.Body.String())
	}

	var resp uploadResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding upload response: %v", err)
	}

	return resp.Key
}

func deleteAs(h *UploadsHandler, who, key string) int {
	req := httptest.NewRequest(http.MethodDelete, "/uploads?key="+key, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req.WithContext(WithUploader(req.Context(), who)))

	return rec.Code
}

func TestUploadsHandlerDeleteOnlyByUploader(t *testing.T) {
	h, _ := fakeS3UploadsHandler(t)
	key := uploadAs(t, h, "alice", "<p>v1</p>")

	for _, who := range []string{"bob", ""} {
		if got := deleteAs(h, who, key); got != http.StatusForbidden {
			t.Fatalf("delete as %q: status = %d, want 403", who, got)
		}
	}

	if got := deleteAs(h, "alice", key); got != http.StatusNoContent {
		t.Fatalf("delete as alice: status = %d, want 204", got)
	}

	if got := deleteAs(h, "alice", key); got != http.StatusNotFound {
		t.Fatalf("second delete: status = %d, want 404", got)
	}
}

func TestUploadsHandlerRepublishKeepsOriginalUploader(t *testing.T) {
	h, _ := fakeS3UploadsHandler(t)
	key := uploadAs(t, h, "alice", "<p>v1</p>")

	if again := uploadAs(t, h, "bob", "<p>v1</p>"); again != key {
		t.Fatalf("identical bytes produced key %q, want %q", again, key)
	}

	if got := deleteAs(h, "bob", key); got != http.StatusForbidden {
		t.Fatalf("delete as republisher: status = %d, want 403", got)
	}

	if got := deleteAs(h, "alice", key); got != http.StatusNoContent {
		t.Fatalf("delete as original uploader: status = %d, want 204", got)
	}
}

func TestUploadsHandlerDeleteRefusesObjectWithoutUploader(t *testing.T) {
	h, backend := fakeS3UploadsHandler(t)
	backend.objects["/test-bucket/uploads/abc123/legacy.html"] = http.Header{}

	if got := deleteAs(h, "alice", "uploads/abc123/legacy.html"); got != http.StatusForbidden {
		t.Fatalf("delete legacy object: status = %d, want 403", got)
	}
}

func TestUploadsHandlerRepublishDoesNotAdoptOwnerlessObject(t *testing.T) {
	h, backend := fakeS3UploadsHandler(t)
	key := uploadAs(t, h, "alice", "<p>legacy</p>")
	backend.objects["/test-bucket/"+key] = http.Header{"Content-Length": {"13"}}

	uploadAs(t, h, "mallory", "<p>legacy</p>")

	if got := deleteAs(h, "mallory", key); got != http.StatusForbidden {
		t.Fatalf("delete after re-publishing ownerless object: status = %d, want 403", got)
	}
}

func TestUploadsHandlerConcurrentFirstPublishKeepsFirstOwner(t *testing.T) {
	h, backend := fakeS3UploadsHandler(t)

	// alice's identical publish lands between mallory's stat and put.
	backend.beforePut = func(objects map[string]http.Header, path string) {
		objects[path] = http.Header{"X-Amz-Meta-Uploader": {"alice"}, "Content-Length": {"13"}}
	}
	key := uploadAs(t, h, "mallory", "<p>shared</p>")

	if got := deleteAs(h, "mallory", key); got != http.StatusForbidden {
		t.Fatalf("delete as race loser: status = %d, want 403", got)
	}

	if got := deleteAs(h, "alice", key); got != http.StatusNoContent {
		t.Fatalf("delete as race winner: status = %d, want 204", got)
	}
}

func TestUploadsHandlerNeverOverwritesAPublishedKey(t *testing.T) {
	h, backend := fakeS3UploadsHandler(t)
	body := "<p>published</p>"
	key := uploadAs(t, h, "alice", body)

	sum := sha256.Sum256([]byte(body))
	if want := "uploads/" + hex.EncodeToString(sum[:]) + "/report.html"; key != want {
		t.Fatalf("key = %q, want the full digest %q", key, want)
	}

	uploadAs(t, h, "bob", body)

	if backend.puts != 1 {
		t.Fatalf("PUTs = %d, want 1: a published key must not be written again", backend.puts)
	}

	backend.objects["/test-bucket/"+key]["Content-Length"] = []string{"3"}

	req := httptest.NewRequest(http.MethodPost, "/uploads?name=report.html", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req.WithContext(WithUploader(req.Context(), "bob")))

	if rec.Code == http.StatusOK || backend.puts != 1 {
		t.Fatalf("publish over an object of another size: status = %d, PUTs = %d, want an error and no PUT", rec.Code, backend.puts)
	}
}

func TestDefaultUploadLimit(t *testing.T) {
	h, backend := fakeS3UploadsHandler(t)
	uploadAs(t, h, "alice", "small")
	chunk := make([]byte, 1<<20)
	var readers []io.Reader
	for range 101 {
		readers = append(readers, bytes.NewReader(chunk))
	}
	zero := io.MultiReader(readers...)
	req := httptest.NewRequest(http.MethodPost, "/uploads?name=large.txt", io.LimitReader(zero, (100<<20)+1))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req.WithContext(WithUploader(req.Context(), "alice")))
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	backend.mu.Lock()
	defer backend.mu.Unlock()
	require.Equal(t, 1, backend.puts)
}
