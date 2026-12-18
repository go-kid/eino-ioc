package skill_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-kid/eino-ioc/skill"
)

func TestRemoteBackendListGetAndAuth(t *testing.T) {
	ctx := context.Background()
	const token = "Bearer test-token"
	mux := http.NewServeMux()
	mux.HandleFunc("/api/skills", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"skills":[{"name":"remote-skill","description":"from http","context":"fork","agent":"agent-a","model":"m1"},{"name":"second","description":"two"}]}`)
	})
	mux.HandleFunc("/api/skills/remote-skill", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"name":"remote-skill","description":"from http","content":"Remote body","base_directory":"/remote/remote-skill"}`)
	})
	mux.HandleFunc("/api/skills-array", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"name":"flat-one","description":"flat list"}]`)
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	backend, err := skill.NewRemoteBackend(&skill.RemoteBackendConfig{
		BaseURL:    ts.URL + "/api/",
		HTTPClient: ts.Client(),
		Headers:    http.Header{"Authorization": []string{token}},
	})
	if err != nil {
		t.Fatal(err)
	}
	list, err := backend.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Name != "remote-skill" || list[1].Name != "second" {
		t.Fatalf("list = %+v", list)
	}
	if list[0].Description != "from http" || list[0].Context != skill.ContextMode("fork") || list[0].Agent != "agent-a" || list[0].Model != "m1" {
		t.Fatalf("frontmatter = %+v", list[0])
	}
	sk, err := backend.Get(ctx, "remote-skill")
	if err != nil {
		t.Fatal(err)
	}
	if sk.Content != "Remote body" || sk.BaseDirectory != "/remote/remote-skill" || sk.Name != "remote-skill" {
		t.Fatalf("skill = %+v", sk)
	}
	if _, err := backend.Get(ctx, "missing"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("missing error = %v", err)
	}

	// An unauthenticated backend gets the HTTP status surfaced as an error.
	noAuth, err := skill.NewRemoteBackend(&skill.RemoteBackendConfig{BaseURL: ts.URL + "/api", HTTPClient: ts.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := noAuth.List(ctx); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("unauthenticated error = %v", err)
	}

	// A bare JSON array is also accepted for List.
	array, err := skill.NewRemoteBackend(&skill.RemoteBackendConfig{BaseURL: ts.URL + "/api", ListPath: "/skills-array", HTTPClient: ts.Client()})
	if err != nil {
		t.Fatal(err)
	}
	flat, err := array.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(flat) != 1 || flat[0].Name != "flat-one" {
		t.Fatalf("flat list = %+v", flat)
	}
}

func TestRemoteBackendConfigValidation(t *testing.T) {
	if _, err := skill.NewRemoteBackend(nil); err == nil {
		t.Fatal("expected error for nil config")
	}
	for _, cfg := range []*skill.RemoteBackendConfig{
		{BaseURL: ""},
		{BaseURL: "not-a-url"},
		{BaseURL: "https://example.com", GetPath: "/skills/current"},
	} {
		if _, err := skill.NewRemoteBackend(cfg); err == nil {
			t.Fatalf("expected config error for %+v", cfg)
		}
	}
}
