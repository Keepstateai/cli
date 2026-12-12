// cruise_why.go: ks cruise why JOB|PIPELINE, what happened to a step or a job that did not finish,
// in the words the service gives (the card the console shows), and the edit-and-rerun of a
// pipeline step (ks cruise pipeline retry --goal).
package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

type plFailureCheck struct {
	Attempt     int      `json:"attempt"`
	Model       string   `json:"model"`
	Passed      bool     `json:"passed"`
	Words       string   `json:"words"`
	Actions     []string `json:"actions"`
	ActionsMore int      `json:"actions_more"`
}

type plFailureButton struct {
	Action  string `json:"action"`
	Label   string `json:"label"`
	Primary bool   `json:"primary"`
	Note    string `json:"note"`
	Tag     string `json:"tag"`
}

// plFailure is the service's own account of a step or job that did not finish.
type plFailure struct {
	Kind    string            `json:"kind"`
	Sure    bool              `json:"sure"`
	Guess   bool              `json:"guess"` // the reason is a best guess from one cheap model call, not a rule
	Reason  string            `json:"reason"`
	Detail  string            `json:"detail"`
	Checks  []plFailureCheck  `json:"checks"`
	Buttons []plFailureButton `json:"buttons"`
}

// printFailure says what happened: the reason (and that it is a guess, where it is), each attempt's
// check, and what the agent did on it.
func printFailure(f *plFailure) {
	if f.Guess {
		outf("What happened (Best guess): %s\n", f.Reason)
	} else {
		outf("What happened: %s\n", f.Reason)
	}
	if !f.Sure {
		outln("Not sure: this is a best reading, not a fact.")
	}
	if strings.TrimSpace(f.Detail) != "" {
		outf("KeepState recorded: %s\n", f.Detail)
	}
	for _, c := range f.Checks {
		outf("  Attempt %d, %s: %s\n", c.Attempt, firstNonEmpty(c.Model, "model"), c.Words)
		for i, a := range c.Actions {
			outf("      %d. %s\n", i+1, a)
		}
		if c.ActionsMore > 0 {
			outf("      and %d more, not kept\n", c.ActionsMore)
		}
	}
}

// hostedCruiseWhy is ks cruise why JOB|PIPELINE.
func hostedCruiseWhy(cr hostedCreds, inv *Invocation) {
	id := strings.TrimSpace(inv.Arg(0))
	switch {
	case strings.HasPrefix(id, "pl_"):
		v, raw := fetchPipeline(cr, id)
		var f *plFailure
		if v.CurrentStage >= 0 && v.CurrentStage < len(v.Stages) {
			f = v.Stages[v.CurrentStage].Failure
		}
		if v.State != "review" || f == nil {
			emit(json.RawMessage(raw), func() {
				outf("Pipeline %s is %s; no step is waiting for your answer, so there is nothing to explain.\n", v.ID, plStateWords(v.State))
				outf("Next: ks cruise pipeline show %s\n", v.ID)
			})
			return
		}
		emit(json.RawMessage(raw), func() {
			s := v.Stages[v.CurrentStage]
			outf("Step %d, %s, did not finish.\n", v.CurrentStage+1, s.Title)
			printFailure(f)
			for _, b := range f.Buttons {
				switch b.Action {
				case "edit_goal":
					outf("%s: ks cruise pipeline retry %s --goal \"<the new task>\"%s\n", firstNonEmpty(b.Tag, "Next"), v.ID, tagWords(b))
				case "retry":
					outf("Or run it as it is: ks cruise pipeline retry %s\n", v.ID)
				case "stop":
					outf("Or end it: ks cruise pipeline stop %s --confirm %s\n", v.ID, v.ID)
				}
			}
		})
	case strings.HasPrefix(id, "job_"):
		var st struct {
			State   string     `json:"state"`
			Failure *plFailure `json:"failure"`
		}
		var raw json.RawMessage
		if err := hostedCall(cr, "GET", inContext(cr, "/api/jobs/"+url.PathEscape(id)+"/status"), nil, &raw); err != nil {
			die(err)
		}
		if err := json.Unmarshal(raw, &st); err != nil {
			die(fmt.Errorf("the control plane answered with a job status this client could not read"))
		}
		emit(json.RawMessage(raw), func() {
			if st.Failure == nil {
				outf("Job %s is %s; it is not waiting for your decision, so there is nothing to explain.\n", id, firstNonEmpty(st.State, "in a state this client does not know"))
				outf("Next: ks cruise status %s\n", id)
				return
			}
			printFailure(st.Failure)
			outf("Next: ks cruise status %s\n", id)
		})
	default:
		fail(&cliError{Code: exitUsage, Kind: "usage", Message: fmt.Sprintf("name a job (job_...) or a pipeline (pl_...); got %q; nothing was read", id)})
	}
}

func tagWords(b plFailureButton) string {
	if b.Tag != "" {
		return "   (" + strings.ToLower(b.Tag) + ": the likeliest fix, not a certain one)"
	}
	return ""
}

// retryWithGoal is ks cruise pipeline retry PIPELINE --goal TEXT: the step waiting for the answer gets
// the new task and runs again; a step that passed is never run again. The digest it names is the one
// just read, so a plan that changed since is refused by the service.
func retryWithGoal(cr hostedCreds, id, goal string) {
	goal = strings.TrimSpace(goal)
	if goal == "" {
		fail(&cliError{Code: exitUsage, Kind: "usage", Message: "--goal needs the new task in words; nothing was sent"})
	}
	v, _ := fetchPipeline(cr, id)
	if v.State != "review" {
		fail(&cliError{Code: exitConflict, Kind: "pipeline_state", Message: fmt.Sprintf("pipeline %s is %s; only a step waiting for your answer can take a new task, and nothing was sent", v.ID, plStateWords(v.State)),
			NextAction: "ks cruise pipeline show " + v.ID})
	}
	var env draftEnvelope
	if err := hostedMutate(cr, "POST", pipelinesRoute+"/"+url.PathEscape(id)+"/decide", map[string]any{"action": "retry_with_goal", "plan_sha": v.PlanSHA, "goal": goal}, &env); err != nil {
		die(err)
	}
	after, err := decodePipeline(env.Data)
	if err != nil {
		die(err)
	}
	emit(env.Data, func() {
		outf("the stage that needed you has its new task and runs again; pipeline %s is %s, under a new plan digest %s\nSteps that passed are not run again.\nNext: ks cruise pipeline show %s --watch\n", after.ID, plStateWords(after.State), short(after.PlanSHA), after.ID)
	})
}
