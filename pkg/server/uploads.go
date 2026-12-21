package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/ethpandaops/panda/pkg/hosted"
	"github.com/ethpandaops/panda/pkg/proxy"
)

// maxLocalUploadBytes caps a single upload held in memory.
const maxLocalUploadBytes int64 = 1 << 30

// Private uploads live only in memory for the server's lifetime ("just for the
// session") — nothing touches disk or leaves the machine until the user
// publishes. The oldest are evicted past either bound, so worst-case memory is
// capped regardless of upload size, and previews unused for uploadTTL are freed
// by a background sweeper so an idle server doesn't pin memory indefinitely.
const (
	uploadMaxItems            = 32
	uploadMaxTotalBytes int64 = 256 << 20 // 256 MiB across all held previews
	uploadTTL                 = time.Hour
	uploadSweepInterval       = 5 * time.Minute

	uploadLinkMaxBytes         int64 = 100_000_000
	uploadLinkTTL                    = 15 * time.Minute
	uploadLinkMaxPending             = 256
	uploadLinkMaxPerConnection       = 4
	uploadLinkMaxReceiving           = 2
)

type uploadLink struct {
	name    string
	owner   string
	grantID string
	expires time.Time
}

type uploadItem struct {
	name        string
	contentType string
	data        []byte
	seq         uint64
	lastAccess  time.Time
	owner       string
	grantID     string
}

type uploadStore struct {
	mu            sync.Mutex
	items         map[string]*uploadItem
	seq           uint64
	totalBytes    int64
	maxItems      int
	maxTotalBytes int64
	links         map[string]uploadLink
	receiving     chan struct{}
	ttl           time.Duration
}

func newUploadStore() *uploadStore {
	return &uploadStore{
		items:         make(map[string]*uploadItem, uploadMaxItems),
		links:         make(map[string]uploadLink),
		receiving:     make(chan struct{}, uploadLinkMaxReceiving),
		maxItems:      uploadMaxItems,
		maxTotalBytes: uploadMaxTotalBytes,
		ttl:           uploadTTL,
	}
}

func (s *uploadStore) put(name, contentType string, data []byte) string {
	return s.putOwned(name, contentType, data, "", "")
}

func (s *uploadStore) putOwned(name, contentType string, data []byte, owner, grantID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.seq++
	id := uuid.NewString()
	s.items[id] = &uploadItem{name: name, contentType: contentType, data: data, seq: s.seq, lastAccess: time.Now(), owner: owner, grantID: grantID}
	s.totalBytes += int64(len(data))

	// Evict oldest past either bound, but never the item we just added.
	for len(s.items) > 1 && (len(s.items) > s.maxItems || s.totalBytes > s.maxTotalBytes) {
		oldestID, oldestSeq := "", ^uint64(0)
		for k, v := range s.items {
			if v.seq < oldestSeq {
				oldestID, oldestSeq = k, v.seq
			}
		}

		s.totalBytes -= int64(len(s.items[oldestID].data))
		delete(s.items, oldestID)
	}

	return id
}

func (s *uploadStore) get(id string) (*uploadItem, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	it, ok := s.items[id]
	if ok {
		it.lastAccess = time.Now()
	}

	return it, ok
}

var (
	errTooManyUploadLinks     = errors.New("too many upload links are waiting for their files; try again in a few minutes")
	errTooManyConnectionLinks = fmt.Errorf("this connection already has %d upload links waiting for their files; use those first", uploadLinkMaxPerConnection)
)

func (s *uploadStore) addLink(link uploadLink) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.dropExpiredLinks(time.Now())

	if len(s.links) >= uploadLinkMaxPending {
		return "", errTooManyUploadLinks
	}

	waiting := 0
	for _, l := range s.links {
		if l.owner == link.owner && l.grantID == link.grantID {
			waiting++
		}
	}

	if waiting >= uploadLinkMaxPerConnection {
		return "", errTooManyConnectionLinks
	}

	token := rand.Text()
	s.links[token] = link

	return token, nil
}

func (s *uploadStore) takeLink(token string, now time.Time) (uploadLink, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	link, ok := s.links[token]
	delete(s.links, token)

	return link, ok && now.Before(link.expires)
}

func (s *uploadStore) dropExpiredLinks(now time.Time) {
	for token, link := range s.links {
		if !now.Before(link.expires) {
			delete(s.links, token)
		}
	}
}

// sweep frees previews that have gone unused for the TTL.
func (s *uploadStore) sweep(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.dropExpiredLinks(now)

	for id, it := range s.items {
		if now.Sub(it.lastAccess) > s.ttl {
			s.totalBytes -= int64(len(it.data))
			delete(s.items, id)
		}
	}
}

// sweeper periodically frees expired previews until done closes.
func (s *uploadStore) sweeper(done <-chan struct{}) {
	t := time.NewTicker(uploadSweepInterval)
	defer t.Stop()

	for {
		select {
		case <-done:
			return
		case now := <-t.C:
			s.sweep(now)
		}
	}
}

// uploadStoredResponse is returned by POST /api/v1/uploads. The file is private
// and in-memory at this point; PreviewPath points at the local preview page.
type uploadStoredResponse struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	PreviewPath string `json:"preview_path"`
	PreviewURL  string `json:"preview_url,omitempty"`
	Next        string `json:"next,omitempty"`
}

func (s *service) ownedUpload(ctx context.Context, id string) (*uploadItem, bool) {
	it, ok := s.uploads.get(id)
	if !ok || it.owner != requestOwner(ctx) {
		return nil, false
	}

	return it, true
}

func uploadName(raw string) string {
	name := path.Base(strings.TrimSpace(raw))
	if name == "" || name == "." || name == ".." || name == "/" {
		return "file"
	}

	return name
}

func uploadContentType(name string) string {
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		return ct
	}

	return "application/octet-stream"
}

// handleUploadsDisabled answers every /api/v1/uploads* route when the operator
// has set server.uploads: false, so `panda upload` fails with the reason
// instead of a bare 404.
func (s *service) handleUploadsDisabled(w http.ResponseWriter, _ *http.Request) {
	writeAPIError(w, http.StatusForbidden, "uploads are disabled on this server (server.uploads: false in config.yaml)")
}

// handleUpload buffers a file into the in-memory session store and returns a
// private preview link. Nothing leaves the machine until the user publishes.
func (s *service) handleUpload(w http.ResponseWriter, r *http.Request) {
	name := uploadName(r.URL.Query().Get("name"))

	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxLocalUploadBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeAPIError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("file exceeds %d bytes", maxLocalUploadBytes))
			return
		}

		writeAPIError(w, http.StatusBadRequest, fmt.Sprintf("reading body: %v", err))

		return
	}

	stored, status, err := s.storeUpload(name, data, "", "")
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, stored)
}

func (s *service) storeUpload(name string, data []byte, owner, grantID string) (uploadStoredResponse, int, error) {
	if len(data) == 0 {
		return uploadStoredResponse{}, http.StatusBadRequest, errors.New("empty body")
	}

	ct := uploadContentType(name)

	// Markdown diagnostics are far easier to read rendered, so convert to a
	// self-contained, sanitized HTML document up front. Everything downstream
	// (preview, publish) then treats it as ordinary HTML.
	if isMarkdown(name) {
		htmlName, htmlData, err := renderMarkdown(name, data)
		if err != nil {
			return uploadStoredResponse{}, http.StatusBadRequest, fmt.Errorf("rendering markdown: %w", err)
		}

		name, data, ct = htmlName, htmlData, "text/html; charset=utf-8"
	}

	id := s.uploads.putOwned(name, ct, data, owner, grantID)

	return uploadStoredResponse{
		ID:          id,
		Name:        name,
		ContentType: ct,
		PreviewPath: "/u/" + id,
	}, http.StatusOK, nil
}

func runUploadCreate(s *service, r *http.Request, args map[string]any) (*httptest.ResponseRecorder, error) {
	rec := httptest.NewRecorder()

	if !s.cfg.UploadsEnabled() {
		s.handleUploadsDisabled(rec, r)
		return rec, nil
	}

	name := strings.TrimSpace(stringArg(args, "name"))
	if name == "" {
		writeAPIError(rec, http.StatusBadRequest, "name is required, e.g. report.html")
		return rec, nil
	}

	content, encoding := stringArg(args, "content"), stringArg(args, "encoding")
	if content == "" && encoding == "" {
		return s.createUploadLink(rec, r, uploadName(name))
	}

	data := []byte(content)

	switch encoding {
	case "":
	case "base64":
		decoded, err := base64.StdEncoding.DecodeString(string(data))
		if err != nil {
			writeAPIError(rec, http.StatusBadRequest, "content is not valid base64")
			return rec, nil
		}

		data = decoded
	default:
		writeAPIError(rec, http.StatusBadRequest, fmt.Sprintf("unknown encoding %q; omit it for text or use base64", encoding))
		return rec, nil
	}

	var grantID string
	if conn, ok := hosted.CallerFrom(r.Context()); ok && conn != nil {
		grantID = conn.GrantID
	}

	stored, status, err := s.storeUpload(uploadName(name), data, requestOwner(r.Context()), grantID)
	if err != nil {
		writeAPIError(rec, status, err.Error())
		return rec, nil
	}

	stored.PreviewURL = s.uploadPreviewURL(stored.ID)
	stored.Next = uploadPreviewNext
	writeJSON(rec, http.StatusOK, stored)

	return rec, nil
}

type uploadLinkResponse struct {
	UploadURL string    `json:"upload_url"`
	Method    string    `json:"method"`
	MaxBytes  int64     `json:"max_bytes"`
	ExpiresAt time.Time `json:"expires_at"`
	Next      string    `json:"next"`
}

func (s *service) createUploadLink(rec *httptest.ResponseRecorder, r *http.Request, name string) (*httptest.ResponseRecorder, error) {
	var grantID string
	if conn, ok := hosted.CallerFrom(r.Context()); ok && conn != nil {
		grantID = conn.GrantID
	}

	expires := time.Now().Add(uploadLinkTTL)

	token, err := s.uploads.addLink(uploadLink{name: name, owner: requestOwner(r.Context()), grantID: grantID, expires: expires})
	if err != nil {
		writeAPIError(rec, http.StatusTooManyRequests, err.Error())
		return rec, nil
	}

	uploadURL := s.serverURL("/upload/" + token)
	if uploadURL == "" {
		writeAPIError(rec, http.StatusServiceUnavailable, "this server has no public address for upload links; pass the file inline as content")
		return rec, nil
	}

	writeJSON(rec, http.StatusOK, uploadLinkResponse{
		UploadURL: uploadURL,
		Method:    http.MethodPut,
		MaxBytes:  uploadLinkMaxBytes,
		ExpiresAt: expires.UTC().Truncate(time.Second),
		Next: fmt.Sprintf("Send the file as the body of one HTTP PUT to upload_url before expires_at, e.g. curl -sS -T %s UPLOAD_URL. "+
			"The link works once. Its response has preview_url: send that to your person, who makes the file public from it.", name),
	})

	return rec, nil
}

func (s *service) handleUploadLink(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength > uploadLinkMaxBytes {
		writeAPIError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("the file is larger than %d bytes", uploadLinkMaxBytes))
		return
	}

	select {
	case s.uploads.receiving <- struct{}{}:
		defer func() { <-s.uploads.receiving }()
	default:
		w.Header().Set("Retry-After", "10")
		writeAPIError(w, http.StatusServiceUnavailable, "panda is receiving other uploads; retry this PUT in a few seconds, the link still works")
		return
	}

	link, ok := s.uploads.takeLink(chi.URLParam(r, "token"), time.Now())
	if !ok {
		writeAPIError(w, http.StatusNotFound, "this upload link is unknown, used or expired; call uploads.create again for a new one")
		return
	}

	ctx := r.Context()

	if s.hosted != nil {
		var err error
		if ctx, err = s.hosted.WithConnection(ctx, link.owner, link.grantID); err != nil {
			writeAPIError(w, http.StatusForbidden, "the connection that made this upload link is no longer active")
			return
		}

		if conn, _ := hosted.CallerFrom(ctx); !conn.Permissions.Feature(proxy.FeatureUploads) {
			hosted.RecordUse(ctx, uploadLinkOperation, false, true)
			writeAPIError(w, http.StatusForbidden, "the connection that made this upload link may no longer upload")
			return
		}
	}

	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, uploadLinkMaxBytes))
	if err != nil {
		hosted.RecordUse(ctx, uploadLinkOperation, true, false)

		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeAPIError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("the file is larger than %d bytes", uploadLinkMaxBytes))
			return
		}

		writeAPIError(w, http.StatusBadRequest, "reading the file: "+err.Error())
		return
	}

	stored, status, err := s.storeUpload(link.name, data, link.owner, link.grantID)
	hosted.RecordUse(ctx, uploadLinkOperation, err != nil, false)

	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	stored.PreviewURL = s.uploadPreviewURL(stored.ID)
	stored.Next = uploadPreviewNext
	writeJSON(w, http.StatusOK, stored)
}

const (
	uploadLinkOperation = "uploads.upload_link"
	uploadPreviewNext   = "Send your person preview_url. The file stays private until they open it and click \"Make public\"."
)

func (s *service) uploadPreviewURL(id string) string {
	return s.serverURL("/u/" + id)
}

func (s *service) serverURL(path string) string {
	switch {
	case s.hosted != nil:
		return s.hosted.BaseURL() + path
	case s.cfg.BaseURL != "":
		return strings.TrimRight(s.cfg.BaseURL, "/") + path
	case s.cfg.Port != 0:
		host := s.cfg.Host
		if host == "" || host == "0.0.0.0" || host == "::" {
			host = "localhost"
		}

		return "http://" + net.JoinHostPort(host, strconv.Itoa(s.cfg.Port)) + path
	default:
		return ""
	}
}

// previewCSP returns the policy for a private upload's raw bytes. They are
// served from the server's own origin, so every type renders in a sandbox, and
// HTML keeps scripts in an opaque origin that cannot reach the server's APIs.
// PDF is exempt: some browsers show a sandboxed PDF blank in a frame, and PDF
// viewers never run a document's script in the serving origin.
func previewCSP(contentType string) string {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}

	switch ct {
	case "text/html":
		return "sandbox allow-scripts allow-downloads; connect-src 'none'; form-action 'none'"
	case "application/pdf":
		return ""
	default:
		return "sandbox"
	}
}

func previewsAsImage(contentType string) bool {
	return strings.HasPrefix(contentType, "image/") && contentType != "image/svg+xml"
}

func previewsInFrame(contentType string) bool {
	return strings.HasPrefix(contentType, "application/pdf") || strings.HasPrefix(contentType, "text/")
}

// handleUploadServeRaw serves a private upload's bytes for the preview page.
// Types the page does not show inline are served as attachments.
func (s *service) handleUploadServeRaw(w http.ResponseWriter, r *http.Request) {
	it, ok := s.ownedUpload(r.Context(), chi.URLParam(r, "id"))
	if !ok {
		http.NotFound(w, r)
		return
	}

	csp := previewCSP(it.contentType)
	if s.hosted != nil {
		csp = strings.TrimPrefix(csp+"; frame-ancestors 'self'", "; ")
	}

	w.Header().Set("Content-Type", it.contentType)
	if csp != "" {
		w.Header().Set("Content-Security-Policy", csp)
	}
	if !previewsAsImage(it.contentType) && !previewsInFrame(it.contentType) {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": it.name}))
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(it.data)
}

// handleUploadPublish streams a stored private upload to the proxy's /uploads
// route (which holds the R2 credentials), making it public.
func (s *service) handleUploadPublish(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID         string `json:"id"`
		Visibility string `json:"visibility,omitempty"` // "" | "public" | "team"
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.ID) == "" {
		writeAPIError(w, http.StatusBadRequest, "id is required")
		return
	}

	it, ok := s.ownedUpload(r.Context(), req.ID)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "upload not found")
		return
	}

	ctx := r.Context()

	if s.hosted != nil {
		principal, _ := hosted.PersonFrom(ctx)

		var err error
		if ctx, err = s.hosted.WithConnection(ctx, principal, it.grantID); err != nil {
			writeAPIError(w, http.StatusForbidden, "the agent connection that prepared this upload was revoked or has expired")
			return
		}
	}

	// Route through the shared proxy helper so publish gets the same treatment as
	// every other proxy-bound request: s.httpClient (User-Agent), attribution
	// forwarding, and the 401/403 invalidate-and-retry.
	requestPath := "/uploads?name=" + url.QueryEscape(it.name)
	if v := strings.TrimSpace(req.Visibility); v != "" {
		requestPath += "&visibility=" + url.QueryEscape(v)
	}
	headers := http.Header{"Content-Type": {"application/octet-stream"}}

	data, status, header, err := s.proxyRequest(ctx, http.MethodPost, requestPath, bytes.NewReader(it.data), headers)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, fmt.Sprintf("publish failed: %v", err))
		return
	}

	if ct := header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}

	w.WriteHeader(status)
	_, _ = w.Write(data)
}

// handleUploadDeletePublished relays a published-upload delete (?key=) to the
// proxy. There is no list counterpart: published URLs are capability URLs, so
// deletion requires already knowing the URL.
func (s *service) handleUploadDeletePublished(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if key == "" {
		writeAPIError(w, http.StatusBadRequest, "key is required")
		return
	}

	data, status, header, err := s.proxyRequest(r.Context(), http.MethodDelete, "/uploads?key="+url.QueryEscape(key), nil, nil)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, fmt.Sprintf("proxy request failed: %v", err))
		return
	}

	if ct := header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}

	w.WriteHeader(status)
	_, _ = w.Write(data)
}

// handleUploadPreviewPage renders the private preview page with a publish button.
func (s *service) handleUploadPreviewPage(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	it, ok := s.ownedUpload(r.Context(), id)
	if !ok {
		http.NotFound(w, r)
		return
	}

	ct := it.contentType

	data := uploadPreviewData{
		ID:      id,
		Name:    it.name,
		RawURL:  "/u/" + id + "/raw",
		IsImage: previewsAsImage(ct),
		IsFrame: previewsInFrame(ct),
		Where:   "this machine",
	}

	if s.hosted != nil {
		data.Where = "panda, visible only to you"

		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		w.Header().Set("X-Frame-Options", "DENY")
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := uploadPreviewTmpl.Execute(w, data); err != nil {
		s.log.WithError(err).Warn("rendering upload preview")
	}
}

type uploadPreviewData struct {
	ID      string
	Name    string
	RawURL  string
	IsImage bool
	IsFrame bool
	Where   string
}

// The preview page is the published page plus an injected header bar: the
// content fills the viewport and renders under the same policy the Worker will
// apply, so what the user sees is exactly what "Make public" will publish.
var uploadPreviewTmpl = template.Must(template.New("preview").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>panda upload — {{.Name}}</title>
<style>
 html,body{height:100%;margin:0}
 body{display:flex;flex-direction:column;font-family:system-ui,-apple-system,sans-serif;color:#111}
 header{flex:none;display:flex;align-items:center;gap:1rem;padding:.8rem 1.25rem;border-bottom:1px solid #ddd;background:#fafafa;font-size:1.05rem}
 .name{font-weight:600;word-break:break-all}
 .meta{color:#666;font-size:.95rem}
 .spacer{flex:1}
 button{background:#111;color:#fff;border:0;border-radius:8px;padding:.6rem 1.25rem;font-size:1rem;cursor:pointer;white-space:nowrap}
 button:disabled{opacity:.5;cursor:default}
 button.secondary{background:transparent;color:inherit;border:1px solid #bbb}
 .url{font-family:monospace;font-size:.95rem;word-break:break-all}
 #out{display:flex;align-items:center;gap:.75rem}
 a{color:#2563eb}
 main{flex:1;min-height:0;display:flex}
 main iframe{flex:1;width:100%;border:0}
 .imgwrap{flex:1;overflow:auto;display:flex;align-items:center;justify-content:center}
 .imgwrap img{max-width:100%;max-height:100%}
 .fallback{margin:auto}
 @media(prefers-color-scheme:dark){
  body{background:#0d1117;color:#e6edf3}
  header{background:#161b22;border-color:#30363d}
  .meta{color:#8b949e}
  button{background:#e6edf3;color:#0d1117}
  a{color:#4493f8}
 }
</style>
</head>
<body>
<header>
 <span class="name">{{.Name}}</span>
 <span class="meta" id="status">Private · in memory on {{.Where}}</span>
 <span class="spacer"></span>
 <span id="out"></span>
 <button id="team" data-id="{{.ID}}" class="secondary">Share with ethPandaOps</button>
 <button id="pub" data-id="{{.ID}}">Make public</button>
</header>
<main>
 {{if .IsImage}}<div class="imgwrap"><img src="{{.RawURL}}" alt="{{.Name}}"></div>
 {{else if .IsFrame}}<iframe src="{{.RawURL}}" title="{{.Name}}"></iframe>
 {{else}}<a class="fallback" href="{{.RawURL}}" download="{{.Name}}">Download {{.Name}}</a>{{end}}
</main>
<script>
const pub=document.getElementById('pub'),team=document.getElementById('team'),
      out=document.getElementById('out'),status=document.getElementById('status');
async function publish(btn,visibility,statusText){
 const other=btn===pub?team:pub, label=btn.textContent;
 btn.disabled=true;other.disabled=true;btn.textContent='Publishing…';
 try{
  const r=await fetch('/api/v1/uploads/publish',{method:'POST',headers:{'Content-Type':'application/json','X-Panda-CSRF':'1'},body:JSON.stringify({id:btn.dataset.id,visibility})});
  if(!r.ok){throw new Error((await r.text())||('HTTP '+r.status))}
  const d=await r.json();
  status.textContent=statusText;
  const link=document.createElement('a');link.href=d.url;link.textContent=d.url;
  const wrap=document.createElement('span');wrap.className='url';wrap.append(link);
  const copy=document.createElement('button');copy.textContent='Copy link';
  copy.addEventListener('click',async()=>{
   await navigator.clipboard.writeText(d.url);
   copy.textContent='Copied ✓';setTimeout(()=>{copy.textContent='Copy link'},1500);
  });
  out.replaceChildren(wrap,copy);
  pub.remove();team.remove();
 }catch(e){
  btn.disabled=false;other.disabled=false;btn.textContent=label;
  out.innerHTML='<span class="meta" style="color:#b00">'+e.message+'</span>';
 }
}
pub.addEventListener('click',()=>publish(pub,'public','Public · expires in 1 year'));
team.addEventListener('click',()=>publish(team,'team','Team-only · GitHub login required · expires in 1 year'));
</script>
</body>
</html>`))
