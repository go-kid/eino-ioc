// Command agent is a compilable example: Eino ADK agent wired by go-kid/ioc.
// Run it with a real config:  go run ./examples/agent -config ./examples/agent/config.example.yaml
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/compose"
	"github.com/go-kid/ioc"
	"github.com/go-kid/ioc/app"
	"github.com/go-kid/ioc/configure/loader"

	"github.com/go-kid/eino-ioc"
)

type AddInput struct {
	A int "json:\"a\" jsonschema_description:\"first number\""
	B int "json:\"b\" jsonschema_description:\"second number\""
}

type Assistant struct {
	Model model.BaseChatModel "wire:\"\""
	Tools []tool.BaseTool     "wire:\"\""
	Agent adk.Agent
}

func (a *Assistant) AfterPropertiesSet(ctx context.Context) error {
	ag, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name:        "eino-ioc-example",
		Description: "An Eino agent wired by go-kid/ioc",
		Instruction: "You are a concise assistant. Use the add tool for arithmetic.",
		Model:       a.Model,
		ToolsConfig: adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{Tools: a.Tools},
		},
	})
	if err != nil {
		return err
	}
	a.Agent = ag
	return nil
}

func main() {
	cfgPath := flag.String("config", "examples/agent/config.example.yaml", "YAML config with eino.chat subtree")
	question := flag.String("q", "Use the add tool to compute 2 + 3, then answer in one short sentence.", "question")
	flag.Parse()

	cfg, err := os.ReadFile(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	addTool, err := utils.InferTool("add", "add two integers", func(_ context.Context, in *AddInput) (string, error) {
		return fmt.Sprintf("%d", in.A+in.B), nil
	})
	if err != nil {
		panic(err)
	}

	root := &Assistant{}
	a, err := ioc.Run(
		app.SetComponents(root, &einoioc.ChatModelComponent{}, addTool),
		app.SetConfigLoader(loader.NewRawLoader(cfg)),
	)
	if err != nil {
		panic(err)
	}
	defer a.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner := adk.NewRunner(ctx, adk.RunnerConfig{Agent: root.Agent})
	iter := runner.Query(ctx, *question)
	for {
		event, ok := iter.Next()
		if !ok {
			break
		}
		if event.Err != nil {
			fmt.Fprintln(os.Stderr, event.Err)
			os.Exit(1)
		}
		if event.Output != nil && event.Output.MessageOutput != nil {
			msg, err := event.Output.MessageOutput.GetMessage()
			if err == nil && msg != nil {
				fmt.Println(msg.Content)
			}
		}
	}
}
