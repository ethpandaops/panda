package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"gopkg.in/yaml.v3"
)

const (
	skillsExtension      = "io.modelcontextprotocol/skills"
	skillsCacheTTLMillis = 5 * 60 * 1000
	skillRequestMaxBytes = 64 << 10
)

//go:embed skills
var skillFS embed.FS

type skill struct {
	URI         string         `json:"uri"`
	Frontmatter map[string]any `json:"frontmatter"`
	Resources   []skillFile    `json:"resources"`
}

type skillFile struct {
	URI    string `json:"uri"`
	Digest string `json:"digest"`
	Size   int    `json:"size"`

	content  []byte
	mimeType string
}

var agentSkills = mustLoadSkills(skillFS, "skills")

func mustLoadSkills(fsys fs.FS, root string) []skill {
	skills, err := loadSkills(fsys, root)
	if err != nil {
		panic(fmt.Sprintf("embedded skills: %v", err))
	}

	return skills
}

func loadSkills(fsys fs.FS, root string) ([]skill, error) {
	dirs, err := fs.ReadDir(fsys, root)
	if err != nil {
		return nil, err
	}

	skills := make([]skill, 0, len(dirs))

	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}

		s, err := loadSkill(fsys, root, dir.Name())
		if err != nil {
			return nil, fmt.Errorf("skill %s: %w", dir.Name(), err)
		}

		skills = append(skills, s)
	}

	return skills, nil
}

func loadSkill(fsys fs.FS, root, name string) (skill, error) {
	s := skill{URI: "skill://" + name + "/SKILL.md"}

	err := fs.WalkDir(fsys, path.Join(root, name), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		content, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}

		sum := sha256.Sum256(content)
		mimeType := mime.TypeByExtension(path.Ext(p))

		if path.Ext(p) == ".md" {
			mimeType = "text/markdown"
		}

		s.Resources = append(s.Resources, skillFile{
			URI:      "skill://" + strings.TrimPrefix(p, root+"/"),
			Digest:   "sha256:" + hex.EncodeToString(sum[:]),
			Size:     len(content),
			content:  content,
			mimeType: mimeType,
		})

		return nil
	})
	if err != nil {
		return skill{}, err
	}

	entry, ok := s.file(s.URI)
	if !ok {
		return skill{}, errors.New("no SKILL.md")
	}

	s.Frontmatter, err = skillFrontmatter(entry.content)
	if err != nil {
		return skill{}, err
	}

	if s.Frontmatter["name"] != name {
		return skill{}, fmt.Errorf("frontmatter name %v does not match its directory", s.Frontmatter["name"])
	}

	if desc, _ := s.Frontmatter["description"].(string); desc == "" {
		return skill{}, errors.New("frontmatter has no description")
	}

	return s, nil
}

func skillFrontmatter(content []byte) (map[string]any, error) {
	rest, ok := bytes.CutPrefix(content, []byte("---\n"))
	if !ok {
		return nil, errors.New("SKILL.md does not start with YAML frontmatter")
	}

	raw, _, ok := bytes.Cut(rest, []byte("\n---\n"))
	if !ok {
		return nil, errors.New("SKILL.md frontmatter is not closed")
	}

	var frontmatter map[string]any
	if err := yaml.Unmarshal(raw, &frontmatter); err != nil {
		return nil, fmt.Errorf("SKILL.md frontmatter: %w", err)
	}

	return frontmatter, nil
}

func (s skill) file(uri string) (skillFile, bool) {
	for _, f := range s.Resources {
		if f.URI == uri {
			return f, true
		}
	}

	return skillFile{}, false
}

func addSkillResources(srv *mcpserver.MCPServer, skills []skill) {
	for _, s := range skills {
		for _, f := range s.Resources {
			name, description := strings.TrimPrefix(f.URI, "skill://"), ""
			if f.URI == s.URI {
				name, _ = s.Frontmatter["name"].(string)
				description, _ = s.Frontmatter["description"].(string)
			}

			srv.AddResource(
				mcp.NewResource(f.URI, name, mcp.WithResourceDescription(description), mcp.WithMIMEType(f.mimeType)),
				func(context.Context, mcp.ReadResourceRequest) ([]mcp.ResourceContents, error) {
					return []mcp.ResourceContents{mcp.TextResourceContents{URI: f.URI, MIMEType: f.mimeType, Text: string(f.content)}}, nil
				},
			)
		}
	}
}

func handleSkillFile(w http.ResponseWriter, r *http.Request) {
	uri := "skill://" + chi.URLParam(r, "*")

	for _, s := range agentSkills {
		if f, ok := s.file(uri); ok {
			w.Header().Set("Content-Type", f.mimeType+"; charset=utf-8")
			_, _ = w.Write(f.content)

			return
		}
	}

	http.NotFound(w, r)
}

type skillsRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		URI string `json:"uri"`
	} `json:"params"`
}

// serveSkills answers the skills/list and skills/get methods of the MCP skills
// extension, which mcp-go does not route, and passes every other request on.
func serveSkills(skills []skill, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)

			return
		}

		body, err := io.ReadAll(io.LimitReader(r.Body, skillRequestMaxBytes+1))
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), r.Body))

		var req skillsRequest
		if err != nil || len(body) > skillRequestMaxBytes || !bytes.Contains(body, []byte(`"skills/`)) ||
			json.Unmarshal(body, &req) != nil || len(req.ID) == 0 {
			next.ServeHTTP(w, r)

			return
		}

		var resp map[string]any

		switch req.Method {
		case "skills/list":
			resp = map[string]any{"result": skillsResult("skills", skills)}
		case "skills/get":
			resp = map[string]any{"error": map[string]any{"code": mcp.INVALID_PARAMS, "message": "No skill is served at " + req.Params.URI}}

			for _, s := range skills {
				if s.URI == req.Params.URI {
					resp = map[string]any{"result": skillsResult("skill", s)}
				}
			}
		default:
			next.ServeHTTP(w, r)

			return
		}

		resp["jsonrpc"] = mcp.JSONRPC_VERSION
		resp["id"] = req.ID

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
}

func skillsResult(key string, value any) map[string]any {
	return map[string]any{
		key:          value,
		"resultType": "complete",
		"ttlMs":      skillsCacheTTLMillis,
		"cacheScope": "public",
	}
}
