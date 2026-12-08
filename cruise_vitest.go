package main

// vitest as a Cruise check (the service's node-vitest ecosystem). vitest and
// Node's own runner read the same test file names, so the service counts a
// tree as a vitest tree only when the project says it uses vitest; init reads
// the same words (the judge's declares, judge/checks.py): a package.json that
// names vitest in dependencies, devDependencies or a script, or a root
// vitest config file. Until the runner list offers vitest every use here is
// inert: offeredRunner("vitest") is nil.

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	vitestConfigFile = regexp.MustCompile(`^vitest\.(config|workspace)\.[cm]?[jt]s$`)
	vitestInScript   = regexp.MustCompile(`(^|[\s;&|])vitest(\s|$)`)
)

// vitestDeclared reports whether the scanned files say the project uses vitest.
func vitestDeclared(root string, files []wsFile) bool {
	for _, f := range files {
		if !strings.Contains(f.rel, "/") && vitestConfigFile.MatchString(f.rel) {
			return true
		}
		if path.Base(f.rel) != "package.json" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f.rel)))
		if err != nil || len(b) > 1<<20 {
			continue
		}
		var pkg struct {
			Deps    map[string]json.RawMessage `json:"dependencies"`
			Dev     map[string]json.RawMessage `json:"devDependencies"`
			Scripts map[string]string          `json:"scripts"`
		}
		if json.Unmarshal(b, &pkg) != nil {
			continue
		}
		if _, ok := pkg.Deps["vitest"]; ok {
			return true
		}
		if _, ok := pkg.Dev["vitest"]; ok {
			return true
		}
		for _, s := range pkg.Scripts {
			if vitestInScript.MatchString(s) {
				return true
			}
		}
	}
	return false
}

// vitestImplied: init's implicit check is vitest, not Node's runner, when the
// runner list offers it and the project declares it. With nothing named.
func vitestImplied(root string, files []wsFile, runner, named string) bool {
	return runner == "" && named == "" && runners.offeredRunner("vitest") != nil && vitestDeclared(root, files)
}

// vitestNamed: a --tests command that runs vitest.
func vitestNamed(named string) bool {
	return strings.HasPrefix(named, "vitest") || strings.HasPrefix(named, "npx vitest") || strings.HasPrefix(named, "npm exec vitest")
}

// rootReader reads a workspace file by its forward-slash path under root.
func rootReader(root string) func(rel string) ([]byte, error) {
	return func(rel string) ([]byte, error) { return os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) }
}
