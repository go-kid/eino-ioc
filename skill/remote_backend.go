package skill

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// RemoteBackendConfig configures RemoteBackend.
type RemoteBackendConfig struct {
	// BaseURL is the root URL of the central skill/prompt repository,
	// for example https://prompts.example.com/api.
	BaseURL string
	// HTTPClient is optional; a client with a 30s timeout is used when nil.
	HTTPClient *http.Client
	// Headers are copied onto every request (for example Authorization).
	Headers http.Header
	// ListPath is appended to BaseURL for List; default "/skills".
	ListPath string
	// GetPath is appended to BaseURL for Get; default "/skills/{name}".
	// The literal {name} is replaced with the URL-escaped skill name.
	GetPath string
}

// RemoteBackend adapts a central HTTP skill/prompt repository to Eino's
// skill.Backend. It is a drop-in replacement for DirBackend:
//
//	GET <BaseURL><ListPath>
//	  200 application/json: either an array of frontmatter objects or
//	  {"skills": [ ... ]}. Object fields: name, description, context, agent, model.
//	GET <BaseURL><GetPath after replacing {name}>
//	  200 application/json: a flat skill object with the same frontmatter fields
//	  plus content (markdown body) and optional base_directory.
//
// Any other status is an error. Use Headers for bearer tokens or other auth;
// use HTTPClient for TLS/proxy/retry customization. If the repository has a
// different wire format, implement Eino's skill.Backend directly instead.
type RemoteBackend struct {
	baseURL  string
	client   *http.Client
	headers  http.Header
	listPath string
	getPath  string
}

// NewRemoteBackend validates the config and builds a RemoteBackend.
func NewRemoteBackend(cfg *RemoteBackendConfig) (*RemoteBackend, error) {
	if cfg == nil {
		return nil, errors.New("skill: nil RemoteBackendConfig")
	}
	rawBase := strings.TrimSpace(cfg.BaseURL)
	if rawBase == "" {
		return nil, errors.New("skill: remote backend base URL is required")
	}
	u, err := url.Parse(rawBase)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("skill: invalid remote backend base URL %q", cfg.BaseURL)
	}
	listPath := cfg.ListPath
	if listPath == "" {
		listPath = "/skills"
	}
	if !strings.HasPrefix(listPath, "/") {
		listPath = "/" + listPath
	}
	getPath := cfg.GetPath
	if getPath == "" {
		getPath = "/skills/{name}"
	}
	if !strings.HasPrefix(getPath, "/") {
		getPath = "/" + getPath
	}
	if !strings.Contains(getPath, "{name}") {
		return nil, errors.New("skill: remote GetPath must contain {name}")
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &RemoteBackend{
		baseURL:  strings.TrimRight(rawBase, "/"),
		client:   client,
		headers:  cfg.Headers.Clone(),
		listPath: listPath,
		getPath:  getPath,
	}, nil
}

func (b *RemoteBackend) endpoint(path string) string {
	return b.baseURL + "/" + strings.TrimLeft(path, "/")
}

func (b *RemoteBackend) getJSON(ctx context.Context, endpoint string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	for k, values := range b.headers {
		for _, v := range values {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set("Accept", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("skill: remote GET %s: %w", endpoint, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("skill: remote GET %s: status %d: %s", endpoint, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("skill: remote GET %s: decode: %w", endpoint, err)
	}
	return nil
}

type remoteFrontMatter struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Context     string `json:"context"`
	Agent       string `json:"agent"`
	Model       string `json:"model"`
}

func (r remoteFrontMatter) toFrontMatter() FrontMatter {
	return FrontMatter{
		Name:        r.Name,
		Description: r.Description,
		Context:     ContextMode(r.Context),
		Agent:       r.Agent,
		Model:       r.Model,
	}
}

// List implements Eino's skill.Backend. It accepts a bare JSON array or an
// object with a skills field.
func (b *RemoteBackend) List(ctx context.Context) ([]FrontMatter, error) {
	var raw json.RawMessage
	if err := b.getJSON(ctx, b.endpoint(b.listPath), &raw); err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	var wire []remoteFrontMatter
	if len(trimmed) > 0 && trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &wire); err != nil {
			return nil, fmt.Errorf("skill: remote list decode: %w", err)
		}
	} else {
		var envelope struct {
			Skills []remoteFrontMatter `json:"skills"`
		}
		if err := json.Unmarshal(trimmed, &envelope); err != nil {
			return nil, fmt.Errorf("skill: remote list decode: %w", err)
		}
		wire = envelope.Skills
	}
	out := make([]FrontMatter, 0, len(wire))
	for _, item := range wire {
		out = append(out, item.toFrontMatter())
	}
	return out, nil
}

type remoteSkill struct {
	remoteFrontMatter
	Content       string `json:"content"`
	BaseDirectory string `json:"base_directory"`
}

// Get implements Eino's skill.Backend.
func (b *RemoteBackend) Get(ctx context.Context, name string) (Skill, error) {
	if strings.TrimSpace(name) == "" {
		return Skill{}, errors.New("skill: empty remote skill name")
	}
	path := strings.ReplaceAll(b.getPath, "{name}", url.PathEscape(name))
	var wire remoteSkill
	if err := b.getJSON(ctx, b.endpoint(path), &wire); err != nil {
		return Skill{}, err
	}
	return Skill{
		FrontMatter:   wire.toFrontMatter(),
		Content:       wire.Content,
		BaseDirectory: wire.BaseDirectory,
	}, nil
}

var _ Backend = (*RemoteBackend)(nil)
