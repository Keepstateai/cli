// pipeline_context.go: pipelines run on a person's own account only. In an
// organization's context (ks context use) a verb that would start, change or
// spend refuses before any request, so nothing is ever charged to the person
// by surprise; a verb that only reads still answers and says whose it shows.
package main

import "fmt"

const ownPipelinesLine = "These are your own pipelines; pipelines do not work in an organization yet."

// pipelineReads are the pipeline verbs that change and spend nothing.
var pipelineReads = map[string]bool{"list": true, "show": true}

// checkPipelineContext is called for every hosted verb before its first
// request.
func checkPipelineContext(cr hostedCreds, inv *Invocation) {
	org := currentContext(cr)
	if org == "" || inv.Cmd == nil {
		return
	}
	path := inv.Cmd.Path
	verb := ""
	switch {
	case len(path) == 3 && path[0] == "cruise" && path[1] == "pipeline":
		verb = path[2]
	case len(path) == 2 && path[0] == "cruise" && path[1] == "why" && len(inv.Arg(0)) > 3 && inv.Arg(0)[:3] == "pl_":
		verb = "show"
	default:
		return
	}
	if pipelineReads[verb] {
		if out.json {
			progress(ownPipelinesLine)
		} else {
			outln(ownPipelinesLine)
		}
		return
	}
	fail(&cliError{Code: exitUsage, Kind: "ks_context_unsupported", WorkStarted: workNo,
		Message:    fmt.Sprintf("pipelines run on your own account only, and this client works in organization %s. Nothing was sent, so nothing was started, changed or spent", sanitize(org)),
		NextAction: "ks context use personal"})
}
