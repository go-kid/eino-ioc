// Command codeviewer is an end-to-end eino-ioc HITL demo: a read-only code
// viewer over a local repository, exposed through the terminal CLI channel.
//
// It wires a MiniMax (OpenAI-compatible) agentic model, adkchat ReAct loop,
// list_files/read_file tools, ask_user_question with explicit recommended
// options, system-forced approval on every read_file call, session history and
// the CLI channel acting as hitl.Responder.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"

	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/go-kid/ioc"
	"github.com/go-kid/ioc/app"
	"github.com/go-kid/ioc/configure/loader"

	"github.com/go-kid/eino-ioc"
	"github.com/go-kid/eino-ioc/approval"
	"github.com/go-kid/eino-ioc/askuser"
	"github.com/go-kid/eino-ioc/channel/cli"
	"github.com/go-kid/eino-ioc/hitl"
	"github.com/go-kid/eino-ioc/kernel"
	"github.com/go-kid/eino-ioc/loop/adkchat"
	"github.com/go-kid/eino-ioc/session"
)

const maxReadLines = 240

// Host consumes the loop plugin and wraps it with runtime plugins (session).
type Host struct {
	Loop    kernel.Loop            `wire:""`
	Plugins []kernel.RuntimePlugin `wire:""`
	Runtime kernel.Runtime
}

// AfterPropertiesSet builds the runtime and applies session/observer plugins.
func (h *Host) AfterPropertiesSet(ctx context.Context) error {
	rt, err := h.Loop.Build(ctx)
	if err != nil {
		return err
	}
	h.Runtime = kernel.Chain(rt, h.Plugins...)
	return nil
}

// workspace confines tool paths to one repository root, including symlink checks.
type workspace struct {
	root string
}

func newWorkspace(root string) (*workspace, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("resolve root: %w", err)
	}
	info, err := os.Stat(real)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("root %q is not a directory", root)
	}
	return &workspace{root: real}, nil
}

func (w *workspace) resolve(rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" || rel == "." {
		return w.root, nil
	}
	if filepath.IsAbs(rel) {
		return "", errors.New("absolute paths are not allowed; use a path relative to the repository root")
	}
	clean := filepath.Clean(rel)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("path escapes the repository root")
	}
	target := filepath.Join(w.root, clean)
	real, err := filepath.EvalSymlinks(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("path %q does not exist", rel)
		}
		return "", fmt.Errorf("resolve path %q: %w", rel, err)
	}
	inside, err := filepath.Rel(w.root, real)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return "", errors.New("path escapes the repository root")
	}
	return real, nil
}

func (w *workspace) relative(abs string) string {
	rel, err := filepath.Rel(w.root, abs)
	if err != nil {
		return filepath.ToSlash(abs)
	}
	return filepath.ToSlash(rel)
}

type listFilesInput struct {
	Path string `json:"path,omitempty" jsonschema_description:"Optional directory path relative to the repository root; defaults to the root."`
}

func (w *workspace) listFiles(in *listFilesInput) (string, error) {
	dir := ""
	if in != nil {
		dir = in.Path
	}
	abs, err := w.resolve(dir)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%q is a file; use read_file", dir)
	}
	const limit = 200
	var entries []string
	truncated := false
	err = filepath.WalkDir(abs, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		entries = append(entries, w.relative(path))
		if len(entries) >= limit {
			truncated = true
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(entries)
	var b strings.Builder
	fmt.Fprintf(&b, "repository root: %s\n", w.root)
	for _, entry := range entries {
		b.WriteString(entry)
		b.WriteByte('\n')
	}
	if truncated {
		fmt.Fprintf(&b, "... truncated at %d files\n", limit)
	}
	if len(entries) == 0 {
		b.WriteString("(no files)\n")
	}
	return b.String(), nil
}

type readFileInput struct {
	Path      string `json:"path" jsonschema_description:"Relative path of the file to read."`
	StartLine int    `json:"start_line,omitempty" jsonschema_description:"Optional 1-based first line."`
	EndLine   int    `json:"end_line,omitempty" jsonschema_description:"Optional 1-based inclusive last line."`
}

func (w *workspace) readFile(in *readFileInput) (string, error) {
	if in == nil || strings.TrimSpace(in.Path) == "" {
		return "", errors.New("path is required")
	}
	abs, err := w.resolve(in.Path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("%q is a directory; use list_files", in.Path)
	}
	if info.Size() > 512*1024 {
		return "", fmt.Errorf("file %q is too large for the viewer (%d bytes)", in.Path, info.Size())
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return "", err
	}
	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	content = strings.TrimSuffix(content, "\n")
	var lines []string
	if content != "" {
		lines = strings.Split(content, "\n")
	}
	total := len(lines)
	if total == 0 {
		return fmt.Sprintf("# %s (empty file)\n", in.Path), nil
	}
	start := in.StartLine
	if start <= 0 {
		start = 1
	}
	if start > total {
		return "", fmt.Errorf("start_line %d is beyond the end of file (%d lines)", start, total)
	}
	end := in.EndLine
	if end <= 0 || end < start {
		end = total
	}
	if end > total {
		end = total
	}
	truncated := false
	if end-start+1 > maxReadLines {
		end = start + maxReadLines - 1
		truncated = true
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s (lines %d-%d of %d)\n", in.Path, start, end, total)
	for lineNo := start; lineNo <= end; lineNo++ {
		fmt.Fprintf(&b, "%4d | %s\n", lineNo, lines[lineNo-1])
	}
	if truncated || end < total {
		fmt.Fprintf(&b, "... %d more line(s); call read_file with start_line=%d to continue\n", total-end, end+1)
	}
	return b.String(), nil
}

func loadEnvFile(path string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read env file: %w", err)
	}
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		value = strings.Trim(value, "\"'")
		if key == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, value)
		}
	}
	return nil
}

func main() {
	configPath := flag.String("config", "examples/codeviewer/config.example.yaml", "YAML config; ${VAR} placeholders are expanded from the environment")
	envFile := flag.String("env-file", "", "optional .env file to load environment variables from before expanding config")
	rootPath := flag.String("root", "examples/codeviewer/sample", "repository root to view")
	sessionID := flag.String("session", "", "session id; empty generates cli-<timestamp>-<rand>")
	sessionDir := flag.String("session-dir", "", "session JSONL directory; empty uses <temp>/eino-ioc-codeviewer-sessions")
	prompt := flag.String("prompt", "", "one-shot user prompt; empty starts the interactive REPL")
	showReasoning := flag.Bool("show-reasoning", false, "print model reasoning when present")
	showUsage := flag.Bool("show-usage", false, "print the final model usage on done")
	flag.Parse()

	if err := loadEnvFile(*envFile); err != nil {
		fmt.Fprintln(os.Stderr, "codeviewer:", err)
		os.Exit(1)
	}
	cfgRaw, err := os.ReadFile(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "codeviewer: read config:", err)
		os.Exit(1)
	}
	if strings.Contains(string(cfgRaw), "${MINIMAX_API_KEY}") && os.Getenv("MINIMAX_API_KEY") == "" {
		fmt.Fprintln(os.Stderr, "codeviewer: MINIMAX_API_KEY is not set; export it or pass -env-file (for example X:\\experiment\\eino-partner\\.env)")
		os.Exit(1)
	}
	cfg := os.ExpandEnv(string(cfgRaw))

	ws, err := newWorkspace(*rootPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "codeviewer:", err)
		os.Exit(1)
	}
	listTool, err := utils.InferTool("list_files", "List files in the repository. Paths are relative to the repository root. Use this before reading files.", func(_ context.Context, in *listFilesInput) (string, error) {
		out, err := ws.listFiles(in)
		if err != nil {
			return "ERROR: " + err.Error(), nil
		}
		return out, nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "codeviewer:", err)
		os.Exit(1)
	}
	readTool, err := utils.InferTool("read_file", "Read a text file with line numbers (read-only). Paths are relative to the repository root. Every read_file call is gated by a human approval; if approval is denied, do not retry the same call.", func(_ context.Context, in *readFileInput) (string, error) {
		out, err := ws.readFile(in)
		if err != nil {
			return "ERROR: " + err.Error(), nil
		}
		return out, nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "codeviewer:", err)
		os.Exit(1)
	}

	if strings.TrimSpace(*sessionDir) == "" {
		*sessionDir = filepath.Join(os.TempDir(), "eino-ioc-codeviewer-sessions")
	}
	store, err := session.NewJSONLStore(*sessionDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "codeviewer: session store:", err)
		os.Exit(1)
	}

	host := &Host{}
	a, err := ioc.Run(
		app.SetComponents(
			host,
			&einoioc.ChatModelComponent{},
			&adkchat.Loop{},
			&hitl.Questions{},
			&hitl.Approvals{},
			&askuser.Component{},
			&approval.Component{},
			&session.Plugin{},
			store,
			listTool,
			readTool,
		),
		app.SetConfigLoader(loader.NewRawLoader([]byte(cfg))),
	)
	if err != nil {
		fmt.Fprintln(os.Stderr, "codeviewer: init:", err)
		os.Exit(1)
	}
	defer a.Close()

	ch, err := cli.New(host.Runtime, cli.Config{
		Prompt:        "codeviewer> ",
		SessionID:     *sessionID,
		ShowReasoning: *showReasoning,
		ShowUsage:     *showUsage,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "codeviewer:", err)
		os.Exit(1)
	}
	fmt.Printf("codeviewer ready | root=%s | session=%s | session_dir=%s\n", ws.root, ch.SessionID(), *sessionDir)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if *prompt != "" {
		err = ch.RunOnce(ctx, *prompt)
	} else {
		err = ch.Run(ctx)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "codeviewer:", err)
		os.Exit(1)
	}
}
