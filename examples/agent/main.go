// Command agent is a compilable example: an AgenticModel + ADK loop plugin wired
// by go-kid/ioc. Run it with a real config:
//
//	go run ./examples/agent -config ./examples/agent/config.example.yaml
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/ioc"
	"github.com/go-kid/ioc/app"
	"github.com/go-kid/ioc/configure/loader"

	"github.com/go-kid/eino-ioc"
	"github.com/go-kid/eino-ioc/kernel"
	"github.com/go-kid/eino-ioc/loop/adkchat"
)

type AddInput struct {
	A int `json:"a" jsonschema_description:"first number"`
	B int `json:"b" jsonschema_description:"second number"`
}

// Assistant consumes the loop plugin: adkchat.Loop is selected through
// kernel.Loop. Its Build result is the executable kernel.Runtime.
type Assistant struct {
	Loop    kernel.Loop `wire:""`
	Runtime kernel.Runtime
}

func (a *Assistant) AfterPropertiesSet(ctx context.Context) error {
	rt, err := a.Loop.Build(ctx)
	if err != nil {
		return err
	}
	a.Runtime = rt
	return nil
}

func main() {
	cfgPath := flag.String("config", "examples/agent/config.example.yaml", "YAML config with eino.chat and eino.loop subtrees")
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
		app.SetComponents(root, &einoioc.ChatModelComponent{}, &adkchat.Loop{}, addTool),
		app.SetConfigLoader(loader.NewRawLoader(cfg)),
	)
	if err != nil {
		panic(err)
	}
	defer a.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	req := &kernel.Request{
		Stream:   true,
		Messages: []*schema.AgenticMessage{schema.UserAgenticMessage(*question)},
	}
	err = root.Runtime.Run(ctx, req, func(ev kernel.Event) error {
		if ev.Type == kernel.EventMessage && ev.Message != nil {
			for _, block := range ev.Message.ContentBlocks {
				if block.AssistantGenText != nil {
					fmt.Print(block.AssistantGenText.Text)
				}
			}
		}
		if ev.Type == kernel.EventDone {
			fmt.Println()
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
