package main

import (
	"strings"
	"testing"
)

func TestWorkspaceListFilesAndReadFile(t *testing.T) {
	ws, err := newWorkspace("sample")
	if err != nil {
		t.Fatal(err)
	}
	listing, err := ws.listFiles(&listFilesInput{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"README.md", "main.go", "store.go", "task.go"} {
		if !strings.Contains(listing, want) {
			t.Fatalf("listing missing %q:\n%s", want, listing)
		}
	}
	content, err := ws.readFile(&readFileInput{Path: "main.go", StartLine: 2, EndLine: 4})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content, "# main.go (lines 2-4 of") || !strings.Contains(content, "   3 | import (") {
		t.Fatalf("ranged read = %q", content)
	}
	all, err := ws.readFile(&readFileInput{Path: "store.go"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(all, "type Store struct") {
		t.Fatalf("full read = %q", all)
	}
}

func TestWorkspaceRejectsOutsidePaths(t *testing.T) {
	ws, err := newWorkspace("sample")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../main.go", "..\\main.go", "C:\\Windows\\win.ini"} {
		if _, err := ws.readFile(&readFileInput{Path: path}); err == nil {
			t.Fatalf("path %q should be rejected", path)
		}
	}
	if _, err := ws.resolve("../"); err == nil {
		t.Fatal("resolve should reject parent directory")
	}
}
