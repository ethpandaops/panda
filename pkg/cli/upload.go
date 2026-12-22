package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/ethpandaops/panda/pkg/operations"
)

var (
	uploadName   string
	uploadPublic bool
	uploadTeam   bool
	uploadNoOpen bool
	uploadDelYes bool
)

var uploadCmd = &cobra.Command{
	GroupID: groupDirect,
	Use:     "upload <file>...",
	Short:   "Upload files to share; private until you publish them",
	Long: `Upload one or more files. Each is kept private in the local server (in memory,
for this session only) and opens a preview page where you can click "Make public"
to get a durable, shareable URL. Nothing leaves your machine until you publish.

Use --public to skip the preview and publish immediately (for scripts/CI).
Use "-" to read from stdin (requires --name for the extension).

Examples:
  panda upload report.html
  panda upload chart.png --public
  cat gas.svg | panda upload - --name gas.svg`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		for _, arg := range args {
			if err := uploadOne(cmd, arg, len(args) == 1); err != nil {
				return err
			}
		}

		return nil
	},
}

func uploadOne(cmd *cobra.Command, arg string, single bool) error {
	var body io.Reader

	name := uploadName

	if arg == "-" {
		if name == "" {
			return fmt.Errorf("--name is required when reading from stdin")
		}

		body = cmd.InOrStdin()
	} else {
		f, err := os.Open(arg)
		if err != nil {
			return fmt.Errorf("opening %s: %w", arg, err)
		}
		defer func() { _ = f.Close() }()

		body = f
		if name == "" {
			name = filepath.Base(arg)
		}
	}

	ctx := commandContext(cmd)

	var link operations.Upload
	if err := callOperation(ctx, operations.UploadsCreate.ID, operations.UploadsCreateArgs{Name: name}, &link); err != nil {
		return err
	}

	stored, err := sendUpload(ctx, link, body)
	if err != nil {
		return err
	}

	base, err := serverBaseURL()
	if err != nil {
		return err
	}

	previewURL, err := previewOn(base, stored.PreviewPath)
	if err != nil {
		return err
	}

	if uploadPublic || uploadTeam {
		visibility := "public"
		if uploadTeam {
			visibility = "team"
		}

		if err := publishUpload(cmd, stored.ID, visibility); err != nil {
			return fmt.Errorf("%s was not published: %w\n\n%s is still a private preview at %s\nShare that link and say it is not public; do not send the file to another service without its owner's agreement",
				stored.Name, err, stored.Name, previewURL)
		}

		return nil
	}

	if isJSON() {
		return printJSON(map[string]string{
			"id":           stored.ID,
			"name":         stored.Name,
			"content_type": stored.ContentType,
			"preview_url":  previewURL,
		})
	}

	fmt.Println(previewURL)
	fmt.Fprintln(os.Stderr, "private preview (session-only) — click \"Make public\" to publish")

	if single && !uploadNoOpen {
		_ = openBrowser(previewURL)
	}

	return nil
}

// previewOn joins the server's address and the preview path it answered with,
// and refuses a path that leads to another site.
func previewOn(base, previewPath string) (string, error) {
	server, err := url.Parse(base)
	if err != nil {
		return "", err
	}

	preview, err := url.Parse(strings.TrimRight(base, "/") + previewPath)
	if err != nil || preview.Scheme != server.Scheme || preview.Host != server.Host || preview.User != nil {
		return "", fmt.Errorf("the server at %s answered with a preview page on another site; panda opens previews only on the server's own address", base)
	}

	return preview.String(), nil
}

func sendUpload(ctx context.Context, link operations.Upload, body io.Reader) (operations.Upload, error) {
	target, err := url.Parse(link.UploadURL)
	if err != nil || link.UploadURL == "" {
		return operations.Upload{}, fmt.Errorf("the server answered uploads.create without an upload link")
	}

	data, status, _, err := serverDo(ctx, http.MethodPut, "/upload/"+path.Base(target.Path), body, nil, nil)
	if err != nil {
		return operations.Upload{}, err
	}

	if status < 200 || status >= 300 {
		return operations.Upload{}, decodeAPIError(status, data)
	}

	var stored operations.Upload
	if err := json.Unmarshal(data, &stored); err != nil {
		return operations.Upload{}, fmt.Errorf("decoding response: %w", err)
	}

	return stored, nil
}

func publishUpload(cmd *cobra.Command, id, visibility string) error {
	reqBody, err := json.Marshal(map[string]string{"id": id, "visibility": visibility})
	if err != nil {
		return err
	}

	data, status, _, err := serverDo(commandContext(cmd), http.MethodPost, "/api/v1/uploads/publish",
		bytes.NewReader(reqBody), nil, map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return err
	}

	if status < 200 || status >= 300 {
		return decodeAPIError(status, data)
	}

	if isJSON() {
		return printJSONBytes(data)
	}

	var result struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return fmt.Errorf("decoding response: %w", err)
	}

	fmt.Println(result.URL)

	return nil
}

var uploadDeleteCmd = &cobra.Command{
	Use:   "delete <url>...",
	Short: "Permanently delete your published upload(s) by URL",
	Long: `Permanently delete published upload(s) you published. Takes the public URL (or
object key). Only the original uploader can delete an object, and each deletion
is confirmed interactively unless --yes is given.

Publishing a new version does not require deleting the old one: every publish
gets its own URL, and links to the old version may already be shared.`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if !uploadDelYes && !term.IsTerminal(int(os.Stdin.Fd())) {
			return fmt.Errorf("refusing to delete in a non-interactive session: deletion is permanent " +
				"and breaks every shared link; run it from a terminal, or pass --yes only if the human owner asked for it")
		}

		in := bufio.NewScanner(cmd.InOrStdin())

		for _, arg := range args {
			key := uploadKeyFromArg(arg)

			if !uploadDelYes && !confirmDelete(in, key) {
				fmt.Printf("kept %s\n", key)
				continue
			}

			query := url.Values{}
			query.Set("key", key)

			data, status, _, err := serverDo(commandContext(cmd), http.MethodDelete, "/api/v1/uploads/published", nil, query, nil)
			if err != nil {
				return err
			}

			if status < 200 || status >= 300 {
				return decodeAPIError(status, data)
			}

			fmt.Printf("deleted %s\n", key)
		}

		return nil
	},
}

func confirmDelete(in *bufio.Scanner, key string) bool {
	fmt.Fprintf(os.Stderr, "Permanently delete %s? Shared links will break and it cannot be restored. [y/N] ", key)

	if !in.Scan() {
		return false
	}

	answer := strings.ToLower(strings.TrimSpace(in.Text()))

	return answer == "y" || answer == "yes"
}

func uploadKeyFromArg(arg string) string {
	if u, err := url.Parse(arg); err == nil && u.Scheme != "" && u.Host != "" {
		return strings.TrimPrefix(u.Path, "/")
	}

	return strings.TrimPrefix(strings.TrimSpace(arg), "/")
}

var openBrowser = func(target string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", target).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", target).Start()
	default:
		return exec.Command("xdg-open", target).Start()
	}
}

func init() {
	rootCmd.AddCommand(uploadCmd)
	uploadCmd.AddCommand(uploadDeleteCmd)
	uploadDeleteCmd.Flags().BoolVarP(&uploadDelYes, "yes", "y", false,
		"Skip the confirmation prompt (required when not running in a terminal)")
	uploadCmd.Flags().StringVar(&uploadName, "name", "",
		"Object filename; its extension sets Content-Type (required for stdin)")
	uploadCmd.Flags().BoolVar(&uploadPublic, "public", false,
		"Publish immediately and print the public URL, skipping the preview")
	uploadCmd.Flags().BoolVar(&uploadTeam, "team", false,
		"Publish immediately to the team-only (GitHub-login-gated) domain, skipping the preview")
	uploadCmd.MarkFlagsMutuallyExclusive("public", "team")
	uploadCmd.Flags().BoolVar(&uploadNoOpen, "no-open", false,
		"Do not open the preview page in a browser")
}
