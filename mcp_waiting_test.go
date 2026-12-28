package main

import (
	"strings"
	"testing"
)

// The local MCP acts with the person's own key, so the service cannot tell it
// from the person: no tool may be able to say run or drop about waiting work.
func TestNoMCPToolCanRunOrDropWaitingWork(t *testing.T) {
	forbidden := []string{"--run-waiting", "--drop-waiting", "--resume"}
	for _, tool := range mcpTools {
		args := map[string]any{}
		for _, p := range tool.Props {
			// a value outside a property's list is refused before any command is
			// built, so only listed ones reach it
			if len(p.Enum) > 0 {
				args[p.Name] = p.Enum[0]
				continue
			}
			switch p.Type {
			case "boolean":
				args[p.Name] = true
			case "number", "integer":
				args[p.Name] = float64(1)
			default:
				args[p.Name] = "--run-waiting"
			}
		}
		// what a model might add on its own is never passed on
		args["run_waiting"], args["drop_waiting"], args["waiting"], args["resume"] = true, true, "run", true
		for _, confirmed := range []bool{false, true} {
			for _, a := range tool.argv(args, confirmed) {
				if a == "--" {
					break // what follows is read as words, never as flags
				}
				for _, f := range forbidden {
					if a == f || strings.HasPrefix(a, f+"=") {
						t.Errorf("%s can pass %s", tool.Name, a)
					}
				}
			}
		}
	}
}
