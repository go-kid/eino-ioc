// Package cli implements a line-oriented terminal channel for eino-ioc.
//
// It reads user turns, calls kernel.Runtime.Run, renders agent messages/tool
// traffic to the terminal and acts as the run's hitl.Responder: questions are
// presented with numbered options and the explicit recommended marker, and
// approval gates ask for a one-shot yes/no decision before the tool runs.
//
// Both interactive REPL (Run) and single-turn scripted execution (RunOnce) use
// the same stdin, so a piped answer script can drive questions and approvals.
package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/hitl"
	"github.com/go-kid/eino-ioc/kernel"
	"github.com/google/uuid"
)

// Config controls a CLI Channel. In defaults to os.Stdin, Out to os.Stdout,
// Prompt to "agent> " and SessionID to a generated cli-<timestamp> value.
type Config struct {
	In            io.Reader
	Out           io.Writer
	Prompt        string
	SessionID     string
	ShowReasoning bool
	ShowUsage     bool
}

// Channel is a terminal channel and hitl.Responder.
type Channel struct {
	runtime       kernel.Runtime
	out           io.Writer
	scanner       *bufio.Scanner
	prompt        string
	sessionID     string
	showReasoning bool
	showUsage     bool
}

// New creates a CLI channel over runtime.
func New(runtime kernel.Runtime, cfg Config) (*Channel, error) {
	if runtime == nil {
		return nil, errors.New("cli: runtime is required")
	}
	in := cfg.In
	if in == nil {
		in = os.Stdin
	}
	out := cfg.Out
	if out == nil {
		out = os.Stdout
	}
	prompt := cfg.Prompt
	if prompt == "" {
		prompt = "agent> "
	}
	sessionID := cfg.SessionID
	if strings.TrimSpace(sessionID) == "" {
		sessionID = "cli-" + time.Now().UTC().Format("20060102-150405") + "-" + uuid.NewString()[:8]
	}
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	return &Channel{
		runtime:       runtime,
		out:           out,
		scanner:       scanner,
		prompt:        prompt,
		sessionID:     sessionID,
		showReasoning: cfg.ShowReasoning,
		showUsage:     cfg.ShowUsage,
	}, nil
}

// SessionID returns the session identifier this channel sends in kernel.Request.
func (c *Channel) SessionID() string { return c.sessionID }

// Run starts the interactive REPL. /exit and /quit end it. Each non-empty line
// is one user turn; HITL answer lines are consumed from the same scanner while
// a turn is in progress.
func (c *Channel) Run(ctx context.Context) error {
	ctx = hitl.WithResponder(ctx, c)
	for {
		fmt.Fprint(c.out, c.prompt)
		line, ok, err := c.readLine()
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if line == "/exit" || line == "/quit" {
			return nil
		}
		req := &kernel.Request{
			ID:        uuid.NewString(),
			SessionID: c.sessionID,
			Messages:  []*schema.AgenticMessage{schema.UserAgenticMessage(line)},
		}
		if err := c.runtime.Run(ctx, req, c.handleEvent); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			fmt.Fprintf(c.out, "[error] %v\n", err)
		}
	}
}

// RunOnce echoes a single user prompt, runs one turn and returns. Stdin lines
// are consumed only as HITL answers; extra piped lines are ignored.
func (c *Channel) RunOnce(ctx context.Context, prompt string) error {
	ctx = hitl.WithResponder(ctx, c)
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return errors.New("cli: empty prompt")
	}
	fmt.Fprintf(c.out, "%s%s\n", c.prompt, prompt)
	req := &kernel.Request{
		ID:        uuid.NewString(),
		SessionID: c.sessionID,
		Messages:  []*schema.AgenticMessage{schema.UserAgenticMessage(prompt)},
	}
	return c.runtime.Run(ctx, req, c.handleEvent)
}

func (c *Channel) handleEvent(ev kernel.Event) error {
	if ev.Internal {
		return nil
	}
	switch ev.Type {
	case kernel.EventMessage:
		c.renderMessage(ev.Message)
	case kernel.EventDone:
		if c.showUsage && ev.Usage != nil {
			fmt.Fprintf(c.out, "[usage] prompt=%d completion=%d total=%d\n", ev.Usage.PromptTokens, ev.Usage.CompletionTokens, ev.Usage.TotalTokens)
		}
	}
	return nil
}

func (c *Channel) renderMessage(msg *schema.AgenticMessage) {
	if msg == nil {
		return
	}
	var text strings.Builder
	var reasoning strings.Builder
	for _, block := range msg.ContentBlocks {
		if block == nil {
			continue
		}
		switch {
		case block.AssistantGenText != nil:
			text.WriteString(block.AssistantGenText.Text)
		case block.Reasoning != nil:
			reasoning.WriteString(block.Reasoning.Text)
		case block.FunctionToolCall != nil:
			fmt.Fprintf(c.out, "[tool] %s %s\n", block.FunctionToolCall.Name, block.FunctionToolCall.Arguments)
		case block.FunctionToolResult != nil:
			fmt.Fprintf(c.out, "[tool result] %s (%d chars)\n", block.FunctionToolResult.Name, countToolResultChars(block.FunctionToolResult))
		}
	}
	if c.showReasoning && strings.TrimSpace(reasoning.String()) != "" {
		fmt.Fprintf(c.out, "[reasoning] %s\n", strings.TrimSpace(reasoning.String()))
	}
	if strings.TrimSpace(text.String()) != "" {
		fmt.Fprintf(c.out, "[assistant] %s\n", strings.TrimRight(text.String(), "\n"))
	}
}

func countToolResultChars(result *schema.FunctionToolResult) int {
	n := 0
	for _, part := range result.Content {
		if part != nil && part.Text != nil {
			n += len([]rune(part.Text.Text))
		}
	}
	return n
}

// AnswerQuestions implements hitl.QuestionAnswerer. It presents questions and
// options on the terminal, marks the recommended option, and reads a numbered
// choice, free text (for questions without options or after 'o'), or Enter to skip.
func (c *Channel) AnswerQuestions(ctx context.Context, req *hitl.QuestionRequest) (*hitl.QuestionAnswer, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	answer := &hitl.QuestionAnswer{Answers: make([]hitl.AnswerItem, 0, len(req.Questions))}
	for i, q := range req.Questions {
		fmt.Fprintf(c.out, "\n[question %d/%d] %s\n", i+1, len(req.Questions), q.Question)
		if q.Header != "" {
			fmt.Fprintf(c.out, "  header: %s\n", q.Header)
		}
		if q.Detail != "" {
			fmt.Fprintf(c.out, "  detail: %s\n", q.Detail)
		}
		for j, opt := range q.Options {
			recommended := ""
			if opt.Recommended {
				recommended = " (recommended)"
			}
			description := ""
			if opt.Description != "" {
				description = " — " + opt.Description
			}
			fmt.Fprintf(c.out, "  %d. %s%s%s\n", j+1, opt.Label, recommended, description)
		}
		item := hitl.AnswerItem{ID: q.ID, Selected: []string{}}
		for {
			hint := "Enter = skip"
			if len(q.Options) > 0 {
				if q.MultiSelect {
					hint = "comma-separated numbers = choose, o = custom, Enter = skip"
				} else {
					hint = "number = choose, o = custom, Enter = skip"
				}
			} else {
				hint = "type an answer, Enter = skip"
			}
			fmt.Fprintf(c.out, "%s\n> ", hint)
			line, ok, err := c.readLine()
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, fmt.Errorf("cli: input closed while waiting for question %q", q.ID)
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			line = strings.TrimSpace(line)
			if line == "" {
				fmt.Fprintln(c.out, "  → skipped")
				break
			}
			if len(q.Options) == 0 {
				item.Custom = line
				fmt.Fprintf(c.out, "  → %s\n", line)
				break
			}
			if strings.EqualFold(line, "o") || strings.EqualFold(line, "other") || strings.EqualFold(line, "custom") {
				fmt.Fprint(c.out, "custom answer> ")
				custom, ok, err := c.readLine()
				if err != nil {
					return nil, err
				}
				if !ok {
					return nil, fmt.Errorf("cli: input closed while waiting for custom answer to %q", q.ID)
				}
				custom = strings.TrimSpace(custom)
				if custom == "" {
					fmt.Fprintln(c.out, "  → skipped")
				} else {
					item.Custom = custom
					fmt.Fprintf(c.out, "  → %s\n", custom)
				}
				break
			}
			selected, err := parseChoices(line, q.Options, q.MultiSelect)
			if err != nil {
				fmt.Fprintf(c.out, "  [invalid] %v\n", err)
				continue
			}
			item.Selected = selected
			fmt.Fprintf(c.out, "  → %s\n", strings.Join(selected, ", "))
			break
		}
		answer.Answers = append(answer.Answers, item)
	}
	return answer, nil
}

func parseChoices(line string, options []hitl.Option, multi bool) ([]string, error) {
	fields := strings.FieldsFunc(line, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
	if len(fields) == 0 {
		return nil, errors.New("no choice")
	}
	if len(fields) > 1 && !multi {
		return nil, errors.New("this question allows only one choice")
	}
	selected := make([]string, 0, len(fields))
	seen := make(map[int]bool, len(fields))
	for _, field := range fields {
		index := 0
		if _, err := fmt.Sscanf(field, "%d", &index); err != nil || index < 1 || index > len(options) {
			return nil, fmt.Errorf("choice %q is not between 1 and %d", field, len(options))
		}
		if seen[index] {
			continue
		}
		seen[index] = true
		selected = append(selected, options[index-1].Label)
	}
	return selected, nil
}

// DecideApproval implements hitl.ApprovalAnswerer. Only y/yes grants one call;
// everything else (including empty input) rejects. EOF becomes Cancelled.
func (c *Channel) DecideApproval(ctx context.Context, req *hitl.ApprovalRequest) (hitl.ApprovalOutcome, error) {
	if ctx.Err() != nil {
		return hitl.Cancelled, nil
	}
	fmt.Fprintf(c.out, "\n[approval] tool %q requires human approval\n", req.ToolName)
	if req.Reason != "" {
		fmt.Fprintf(c.out, "  reason: %s\n", req.Reason)
	}
	if len(req.Arguments) > 0 {
		fmt.Fprintf(c.out, "  args: %s\n", string(req.Arguments))
	}
	fmt.Fprint(c.out, "Allow once? [y/N] > ")
	line, ok, err := c.readLine()
	if err != nil {
		return hitl.Unavailable, err
	}
	if !ok {
		fmt.Fprintln(c.out, "  → cancelled (input closed)")
		return hitl.Cancelled, nil
	}
	if ctx.Err() != nil {
		return hitl.Cancelled, nil
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		fmt.Fprintln(c.out, "  → allowed-once")
		return hitl.AllowedOnce, nil
	default:
		fmt.Fprintln(c.out, "  → rejected")
		return hitl.Rejected, nil
	}
}

func (c *Channel) readLine() (string, bool, error) {
	if !c.scanner.Scan() {
		if err := c.scanner.Err(); err != nil {
			return "", false, err
		}
		return "", false, nil
	}
	return c.scanner.Text(), true, nil
}

var _ hitl.Responder = (*Channel)(nil)
