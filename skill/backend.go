// Package skill integrates Eino ADK's official skill middleware with eino-ioc.
//
// Eino's adk/middlewares/skill injects the Skills System instruction and a skill
// tool into a ChatModelAgent. The tool is backed by Eino's einoskill.Backend
// interface (List/Get). This package supplies:
//
//   - DirBackend: a local directory backend that reads <dir>/<skill>/SKILL.md
//   - Component: an ioc component implementing the typed ChatModelAgentMiddleware
//     for *schema.AgenticMessage; inject a custom einoskill.Backend, or configure
//     directories through the optional eino.skill subtree.
//
// The official Eino middleware remains the source of truth for prompts, the
// skill tool and fork/inline execution modes. Custom backends (database, object
// store, embedded FS, ...) only need to implement Eino's einoskill.Backend.
package skill

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	einoskill "github.com/cloudwego/eino/adk/middlewares/skill"
	"gopkg.in/yaml.v3"
)

// Backend is Eino's skill backend seam: List returns skill metadata, Get returns
// one skill including its content.
type Backend = einoskill.Backend

// FrontMatter is the YAML frontmatter schema parsed from SKILL.md.
type FrontMatter = einoskill.FrontMatter

// Skill is a loaded skill definition.
type Skill = einoskill.Skill

// ContextMode is Eino's skill execution mode (inline by default, fork or
// fork_with_context for sub-agent execution).
type ContextMode = einoskill.ContextMode

const skillFileName = "SKILL.md"

// DirBackend loads skills from local directories. Only immediate subdirectories
// of each dir are scanned, and each must contain a SKILL.md file (the same
// layout as Eino's filesystem skill backend). Multiple dirs are merged; a
// duplicate skill name is an error.
type DirBackend struct {
	dirs []string
}

// NewDirBackend validates dirs and creates a directory-backed skill backend.
func NewDirBackend(dirs ...string) (*DirBackend, error) {
	if len(dirs) == 0 {
		return nil, errors.New("skill: at least one skills directory is required")
	}
	absDirs := make([]string, 0, len(dirs))
	seen := make(map[string]struct{}, len(dirs))
	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" {
			return nil, errors.New("skill: empty skills directory")
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			return nil, fmt.Errorf("skill: resolve %q: %w", dir, err)
		}
		info, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("skill: skills directory %q: %w", dir, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("skill: %q is not a directory", dir)
		}
		if _, ok := seen[abs]; ok {
			continue
		}
		seen[abs] = struct{}{}
		absDirs = append(absDirs, abs)
	}
	return &DirBackend{dirs: absDirs}, nil
}

// Dirs returns the absolute skill directories in configuration order.
func (b *DirBackend) Dirs() []string {
	return append([]string(nil), b.dirs...)
}

// List implements einoskill.Backend.
func (b *DirBackend) List(ctx context.Context) ([]FrontMatter, error) {
	skills, err := b.loadAll(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]FrontMatter, 0, len(skills))
	for _, s := range skills {
		out = append(out, s.FrontMatter)
	}
	return out, nil
}

// Get implements einoskill.Backend.
func (b *DirBackend) Get(ctx context.Context, name string) (Skill, error) {
	skills, err := b.loadAll(ctx)
	if err != nil {
		return Skill{}, err
	}
	for _, s := range skills {
		if s.Name == name {
			return s, nil
		}
	}
	return Skill{}, fmt.Errorf("skill not found: %s", name)
}

func (b *DirBackend) loadAll(ctx context.Context) ([]Skill, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var skills []Skill
	origins := make(map[string]string)
	for _, base := range b.dirs {
		entries, err := os.ReadDir(base)
		if err != nil {
			return nil, fmt.Errorf("skill: read skills directory %q: %w", base, err)
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			dir := filepath.Join(base, entry.Name())
			path := filepath.Join(dir, skillFileName)
			data, err := os.ReadFile(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("skill: read %q: %w", path, err)
			}
			sk, err := parseSkill(path, data)
			if err != nil {
				return nil, err
			}
			if prev, ok := origins[sk.Name]; ok {
				return nil, fmt.Errorf("skill: duplicate name %q in %q and %q", sk.Name, prev, dir)
			}
			origins[sk.Name] = dir
			skills = append(skills, sk)
		}
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })
	return skills, nil
}

func parseSkill(path string, data []byte) (Skill, error) {
	fmText, content, err := parseFrontmatter(string(data))
	if err != nil {
		return Skill{}, fmt.Errorf("skill: %q: %w", path, err)
	}
	var fm FrontMatter
	if err := yaml.Unmarshal([]byte(fmText), &fm); err != nil {
		return Skill{}, fmt.Errorf("skill: %q: unmarshal frontmatter: %w", path, err)
	}
	if strings.TrimSpace(fm.Name) == "" {
		return Skill{}, fmt.Errorf("skill: %q: frontmatter is missing name", path)
	}
	return Skill{
		FrontMatter:   fm,
		Content:       strings.TrimSpace(content),
		BaseDirectory: filepath.Dir(path),
	}, nil
}

func parseFrontmatter(data string) (frontmatter, content string, err error) {
	const delimiter = "---"
	data = strings.ReplaceAll(data, "\r\n", "\n")
	data = strings.TrimSpace(data)
	if !strings.HasPrefix(data, delimiter) {
		return "", "", errors.New("file does not start with frontmatter delimiter")
	}
	rest := data[len(delimiter):]
	endIdx := strings.Index(rest, "\n"+delimiter)
	if endIdx == -1 {
		return "", "", errors.New("frontmatter closing delimiter not found")
	}
	frontmatter = strings.TrimSpace(rest[:endIdx])
	content = strings.TrimPrefix(rest[endIdx+len("\n"+delimiter):], "\n")
	return frontmatter, content, nil
}

var _ Backend = (*DirBackend)(nil)
