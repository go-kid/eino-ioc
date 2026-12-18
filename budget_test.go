package einoioc_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/ioc"
	"github.com/go-kid/ioc/app"
	"github.com/go-kid/ioc/configure/loader"

	"github.com/go-kid/eino-ioc"
)

func TestBudgetModelGenerate(t *testing.T) {
	budget := einoioc.NewTokenBudget(10)
	m := einoioc.NewBudgetModel(&stubModel{reply: "ok", totalTokens: 6}, budget)
	if _, err := m.Generate(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if budget.Used() != 6 || budget.Remaining() != 4 {
		t.Fatalf("used=%d remaining=%d", budget.Used(), budget.Remaining())
	}
	if _, err := m.Generate(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if budget.Used() != 12 || !budget.Exceeded() {
		t.Fatalf("used=%d exceeded=%v", budget.Used(), budget.Exceeded())
	}
	if _, err := m.Generate(context.Background(), nil); !errors.Is(err, einoioc.ErrBudgetExceeded) {
		t.Fatalf("third call error = %v, want ErrBudgetExceeded", err)
	}
}

func TestBudgetModelStream(t *testing.T) {
	budget := einoioc.NewTokenBudget(100)
	m := einoioc.NewBudgetModel(&stubModel{reply: "streamed", totalTokens: 9}, budget)
	sr, err := m.Stream(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sr.Close()
	var text strings.Builder
	for {
		chunk, err := sr.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		text.WriteString(agenticText(chunk))
	}
	if text.String() != "streamed" || budget.Used() != 9 {
		t.Fatalf("text=%q used=%d", text.String(), budget.Used())
	}
}

func TestBudgetPostProcessorWithIOC(t *testing.T) {
	ts := chatStub(t, nil)
	defer ts.Close()
	pp, budget := einoioc.NewBudgetPostProcessor(1000)
	root := &ChatRoot{}
	a, err := ioc.Run(
		app.SetComponents(root, &einoioc.ChatModelComponent{}, pp),
		app.SetConfigLoader(loader.NewRawLoader(chatConfigYAML(ts.URL))),
	)
	if err != nil {
		t.Fatalf("ioc.Run: %v", err)
	}
	defer a.Close()
	if _, ok := root.Model.(*einoioc.BudgetModel); !ok {
		t.Fatalf("model type = %T, want *einoioc.BudgetModel", root.Model)
	}
	if _, err := root.Model.Generate(context.Background(), []*schema.AgenticMessage{schema.UserAgenticMessage("hi")}); err != nil {
		t.Fatal(err)
	}
	if budget.Used() != 7 {
		t.Fatalf("budget used = %d, want 7", budget.Used())
	}
}

var _ model.AgenticModel = (*einoioc.BudgetModel)(nil)
