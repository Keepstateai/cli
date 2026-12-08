package main

import (
	"os"
	"path/filepath"
	"strings"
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

func TestTheNameScanChecksTheDeclaration(t *testing.T) {
	scan := func(files map[string]string, assumed string) string {
		root, fs := vitestTree(t, files)
		shas := map[string]string{}
		for _, f := range fs {
			shas[f.rel] = strings.Repeat("0", 64)
		}
		return strings.Join(ks072DiscoverRead(shas, nil, rootReader(root), assumed).WithTests, ",")
	}
	base := func(pkg string) map[string]string {
		return map[string]string{"test/a.test.js": "x", "package-lock.json": "{}", "package.json": pkg}
	}
	for name, pkg := range map[string]string{"dev": `{"devDependencies":{"vitest":"2.1.9"}}`, "script": `{"scripts":{"test":"tsc && vitest"}}`} {
		if got := scan(base(pkg), ""); got != "node,node-vitest" {
			t.Fatalf("%s: %s", name, got)
		}
	}
	for name, pkg := range map[string]string{"plain": `{"scripts":{"test":"node --test"}}`, "lookalike": `{"devDependencies":{"vitest-fetch-mock":"1"}}`, "bad": `{nope`} {
		if got := scan(base(pkg), ""); got != "node" {
			t.Fatalf("%s: a Node tree that does not name vitest lists %s", name, got)
		}
	}
	if got := scan(base(`{}`), "node-vitest"); got != "node,node-vitest" {
		t.Fatalf("a draft bound to vitest keeps its ecosystem: %s", got)
	}
	// names alone: no content, only a root config declares
	if got := strings.Join(ks072Discover(map[string]string{"test/a.test.js": "0", "package.json": "0"}, nil).WithTests, ","); got != "node" {
		t.Fatalf("names only: %s", got)
	}
	if got := strings.Join(ks072Discover(map[string]string{"test/a.test.js": "0", "vitest.config.ts": "0"}, nil).WithTests, ","); got != "node,node-vitest" {
		t.Fatalf("root config by name: %s", got)
	}
}

func TestVitestIsImpliedOnlyWhileTheListOffersIt(t *testing.T) {
	root, files := vitestTree(t, map[string]string{"package.json": `{"devDependencies":{"vitest":"2.1.9"}}`})
	def := runners.byRunner["vitest"]
	if def == nil {
		t.Fatal("the vendored runner list has no vitest")
	}
	if !def.Offered {
		t.Fatal("vitest is not offered by the vendored list")
	}
	def.Offered = false
	if vitestImplied(root, files, "", "") {
		t.Fatal("vitest is chosen while the list hides it")
	}
	def.Offered = true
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
