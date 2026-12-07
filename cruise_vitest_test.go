package main

import (
	"os"
	"path/filepath"
	"testing"
)

// vitest as a Cruise check: init reads the judge's words for "this project
// uses vitest", and chooses it only when the runner list offers it.

func vitestTree(t *testing.T, files map[string]string) (string, []wsFile) {
	t.Helper()
	root := t.TempDir()
	var out []wsFile
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		out = append(out, wsFile{rel: rel})
	}
	return root, out
}

func TestVitestDeclaredReadsTheJudgesWords(t *testing.T) {
	yes := map[string]string{
		"dev":    `{"devDependencies":{"vitest":"2.1.9"}}`,
		"dep":    `{"dependencies":{"vitest":"2.1.9"}}`,
		"script": `{"scripts":{"test":"CI=1 vitest run"}}`,
		"chain":  `{"scripts":{"test":"tsc && vitest"}}`,
	}
	for name, pkg := range yes {
		root, files := vitestTree(t, map[string]string{"package.json": pkg})
		if !vitestDeclared(root, files) {
			t.Fatalf("%s: vitest is named and not read", name)
		}
	}
	root, files := vitestTree(t, map[string]string{"package.json": "{}", "vitest.config.ts": "export default {}\n"})
	if !vitestDeclared(root, files) {
		t.Fatal("a root vitest config is not read")
	}
	no := map[string]string{
		"plain":      `{"scripts":{"test":"node --test"}}`,
		"jest":       `{"devDependencies":{"jest":"29.0.0"},"scripts":{"test":"jest"}}`,
		"lookalike":  `{"devDependencies":{"vitest-fetch-mock":"1.0.0"},"scripts":{"test":"echo vitesting"}}`,
		"not json":   `{nope`,
		"empty file": ``,
	}
	for name, pkg := range no {
		root, files := vitestTree(t, map[string]string{"package.json": pkg})
		if vitestDeclared(root, files) {
			t.Fatalf("%s: vitest is read where it is not named", name)
		}
	}
	root, files = vitestTree(t, map[string]string{"package.json": "{}", "sub/vitest.config.ts": "x"})
	if vitestDeclared(root, files) {
		t.Fatal("a nested vitest config declares the project")
	}
}

func TestVitestIsImpliedOnlyWhileTheListOffersIt(t *testing.T) {
	root, files := vitestTree(t, map[string]string{"package.json": `{"devDependencies":{"vitest":"2.1.9"}}`})
	def := runners.byRunner["vitest"]
	if def == nil {
		t.Fatal("the vendored runner list has no vitest")
	}
	if def.Offered {
		t.Fatal("vitest is offered before a passing production gate")
	}
	if vitestImplied(root, files, "", "") {
		t.Fatal("vitest is chosen while the list hides it")
	}
	def.Offered = true
	defer func() { def.Offered = false }()
	if !vitestImplied(root, files, "", "") {
		t.Fatal("an offered vitest is not chosen for a project that declares it")
	}
	if vitestImplied(root, files, "node", "") || vitestImplied(root, files, "", "npm test") {
		t.Fatal("a named check is overridden")
	}
	if !vitestNamed("npx vitest run") || vitestNamed("npm test") {
		t.Fatal("--tests naming vitest")
	}
	if checkRunnerOf(map[string]any{"command": "npx vitest run"}) != "vitest" {
		t.Fatal("a manifest's vitest command reads as another runner")
	}
}
