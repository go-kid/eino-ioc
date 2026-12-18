// Package askuser provides the model-facing ask_user_question tool plugin.
//
// The tool blocks while the injected hitl.Questions service waits for a human
// answerer, then returns the answer as an ordinary JSON tool result so the
// same ReAct loop continues. The tool is registered once in BeforeAgent and is
// always present in the model tool list (stable prompt/tools prefix).
package askuser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/hitl"
)

// DefaultToolName is the model-facing tool name.
const DefaultToolName = "ask_user_question"

const toolDescription = "Ask the user concise, direct, self-contained questions when you need confirmation, " +
	"a choice, or missing information before proceeding. Use distinct, stable question ids. " +
	"For each question, if you have a recommendation, place the recommended option first and set " +
	"recommended=true on it; at most one option may be recommended. The recommended option's label " +
	"stays clean (do not append a suffix like (Recommended)). " +
	"An answer item with empty selected and no custom means the user skipped that question: continue " +
	"without it, do not ask it again, and do not treat the skip as permission. " +
	"If the tool result contains an error field, no answer was collected. " +
	"Use this tool only for clarification or preferences, never to request permission to run a tool."

// Component is an ioc middleware component. Register it and hitl.Questions; ioc
// injects both into adkchat.Loop.Handlers and this component respectively.
type Component struct {
	adk.TypedBaseChatModelAgentMiddleware[*schema.AgenticMessage]
	Questions *hitl.Questions `wire:""`

	initialized bool
	tool        tool.InvokableTool
}

type askInput struct {
	Questions []askQuestion `json:"questions" jsonschema_description:"Questions to ask the user before continuing."`
}

type askQuestion struct {
	ID          string      `json:"id" jsonschema_description:"Stable id for this question; echoed in the answer."`
	Header      string      `json:"header,omitempty" jsonschema_description:"Optional short heading, such as Confirm or Choose Mode."`
	Question    string      `json:"question" jsonschema_description:"The specific question to ask the user."`
	Detail      string      `json:"detail,omitempty" jsonschema_description:"Optional supporting context shown with the question."`
	Options     []askOption `json:"options,omitempty" jsonschema_description:"Optional choices to show the user. Put the recommended choice first and set its recommended field to true."`
	MultiSelect bool        `json:"multi_select,omitempty" jsonschema_description:"Whether the user may select more than one option. Defaults to false."`
}

type askOption struct {
	Label       string `json:"label" jsonschema_description:"Short user-facing option label."`
	Description string `json:"description,omitempty" jsonschema_description:"Optional explanation of the tradeoff or impact."`
	Recommended bool   `json:"recommended,omitempty" jsonschema_description:"Set true for the option you recommend; the recommended option must be the first option and only one option may be recommended."`
}

// AfterPropertiesSet validates the injected service and builds the tool.
func (c *Component) AfterPropertiesSet() error {
	if c == nil {
		return errors.New("askuser: nil component")
	}
	if c.Questions == nil {
		return errors.New("askuser: hitl.Questions is required; register &hitl.Questions{}")
	}
	t, err := utils.InferTool(DefaultToolName, toolDescription, func(ctx context.Context, in *askInput) (string, error) {
		return c.handleAsk(ctx, in)
	})
	if err != nil {
		return fmt.Errorf("askuser: build tool: %w", err)
	}
	c.tool = t
	c.initialized = true
	return nil
}

// BeforeAgent adds ask_user_question to the run's tool list. The tool stays
// present for every model call, including after compaction or an answered
// question, so the tool-definition prefix remains stable.
func (c *Component) BeforeAgent(ctx context.Context, runCtx *adk.ChatModelAgentContext) (context.Context, *adk.ChatModelAgentContext, error) {
	if c == nil || !c.initialized || c.tool == nil {
		return ctx, runCtx, errors.New("askuser: Component is not initialized")
	}
	runCtx.Tools = append(runCtx.Tools, c.tool)
	return ctx, runCtx, nil
}

func (c *Component) handleAsk(ctx context.Context, in *askInput) (string, error) {
	if in == nil {
		return askToolError("invalid_arguments", "questions are required"), nil
	}
	req := &hitl.QuestionRequest{Questions: make([]hitl.Question, 0, len(in.Questions))}
	for _, q := range in.Questions {
		hq := hitl.Question{
			ID:          q.ID,
			Header:      q.Header,
			Question:    q.Question,
			Detail:      q.Detail,
			MultiSelect: q.MultiSelect,
		}
		for _, opt := range q.Options {
			hq.Options = append(hq.Options, hitl.Option{Label: opt.Label, Description: opt.Description, Recommended: opt.Recommended})
		}
		req.Questions = append(req.Questions, hq)
	}
	if err := req.Validate(); err != nil {
		return askToolError("invalid_question", err.Error()), nil
	}
	answer, err := c.Questions.Ask(ctx, req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		code := "ask_user_failed"
		if errors.Is(err, hitl.ErrNoAnswerer) {
			code = "no_user_answerer"
		}
		return askToolError(code, err.Error()), nil
	}
	data, err := json.Marshal(answer)
	if err != nil {
		return "", fmt.Errorf("askuser: encode answer: %w", err)
	}
	return string(data), nil
}

func askToolError(code, message string) string {
	data, _ := json.Marshal(struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}{Error: code, Message: message})
	return string(data)
}

var _ adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage] = (*Component)(nil)
