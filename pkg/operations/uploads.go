package operations

import "time"

type UploadsCreateArgs struct {
	Name     string `json:"name" required:"true" description:"File name with extension, e.g. report.html, notes.md or logs.tar.gz; markdown is rendered to HTML"`
	Content  string `json:"content,omitempty" description:"The file's content, for a small file. Omit it to get a one-time upload_url and send the file from disk with an HTTP PUT, up to 100 MB"`
	Encoding string `json:"encoding,omitempty" enum:"base64" description:"base64 when content is base64-encoded binary, e.g. an image"`
}

// Upload is the answer of uploads.create. With content it is the stored file:
// ID, Name, ContentType and the preview to send the person. Without content
// it is a one-time link: send the file as the body of an HTTP Method request
// to UploadURL before ExpiresAt, which answers with the stored file. Next says
// what to do with it.
type Upload struct {
	ID          string     `json:"id,omitempty"`
	Name        string     `json:"name,omitempty"`
	ContentType string     `json:"content_type,omitempty"`
	PreviewPath string     `json:"preview_path,omitempty"`
	PreviewURL  string     `json:"preview_url,omitempty"`
	UploadURL   string     `json:"upload_url,omitempty"`
	Method      string     `json:"method,omitempty"`
	MaxBytes    int64      `json:"max_bytes,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	Next        string     `json:"next"`
}
