// cruise_pipeline_answer: the planner's one round of questions in ks cruise pipeline. A goal the
// planner finds unclear is asked about before it is planned: at most three questions, each with a
// default. ks cruise pipeline plan shows them at a terminal and reads the answers; --answer
// id=value (repeatable) and --accept-defaults answer without one; with no terminal and neither
// flag the verb stops with exit 7 and names the plan, so a script can answer later with
// ks cruise pipeline answer. The route is the console's question card's too.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
)

type plQuestion struct {
	ID      string   `json:"id"`
	Text    string   `json:"text"`
	Options []string `json:"options,omitempty"`
	Default string   `json:"default"`
}

// plOffer is what a plan that stopped on the rules offers instead (a session, for a goal that
// needs a browser).
type plOffer struct {
	Kind    string `json:"kind"`
	Words   string `json:"words"`
	Href    string `json:"href"`
	Command string `json:"command"`
}

// plAnswerGiven is what the person said on the command line.
type plAnswerGiven struct {
	Answers  map[string]string
	Defaults bool
	Stop     bool
}

func (g plAnswerGiven) any() bool { return len(g.Answers) > 0 || g.Defaults || g.Stop }

// plAnswerFlags reads --answer id=value, --accept-defaults and --stop; a flag that cannot be
// read or that contradicts another is refused before anything is sent.
func plAnswerFlags(inv *Invocation) plAnswerGiven {
	g := plAnswerGiven{Answers: map[string]string{}, Defaults: inv.Bool("accept-defaults"), Stop: inv.Bool("stop")}
	for _, kv := range inv.List("answer") {
		k, v, ok := strings.Cut(kv, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			fail(&cliError{Code: exitUsage, Kind: "usage", Message: fmt.Sprintf("--answer takes ID=VALUE (got %q); nothing was sent", kv)})
		}
		if _, dup := g.Answers[k]; dup {
			fail(&cliError{Code: exitUsage, Kind: "usage", Message: fmt.Sprintf("--answer %s is given twice; nothing was sent", k)})
		}
		g.Answers[k] = v
	}
	if g.Stop && (g.Defaults || len(g.Answers) > 0) {
		fail(&cliError{Code: exitUsage, Kind: "usage", Message: "--stop ends the plan, so it cannot go with --answer or --accept-defaults; nothing was sent"})
	}
	return g
}

// planQuestionsDetail is the refusal's own facts: which plan waits and what it asks.
type planQuestionsDetail struct {
	PlanID    string       `json:"plan_id"`
	Questions []plQuestion `json:"questions"`
}

func (d planQuestionsDetail) detailLines() []string {
	lines := []string{fmt.Sprintf("plan %s asks %s:", d.PlanID, questionCount(len(d.Questions), "question"))}
	for i, q := range d.Questions {
		lines = append(lines, fmt.Sprintf("  %d. %s  [%s] default: %s", i+1, sanitize(q.Text), sanitize(q.ID), sanitize(q.Default)))
	}
	return lines
}

func questionCount(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + one + "s"
}

// printPlanQuestions says what a waiting plan asks, each with its default, and how to answer.
func printPlanQuestions(w io.Writer, rec plPlanRec) {
	fmt.Fprintf(w, "plan %s  %s\n", rec.ID, strings.ToUpper("waiting for your answers"))
	autoWords(w, "  ", fmt.Sprintf("The planner asks %s before it plans. Each has a default, which is used when you do not answer. Nothing is built until you approve a plan.", questionCount(len(rec.Questions), "question")))
	for i, q := range rec.Questions {
		fmt.Fprintf(w, "  %d. %s\n", i+1, sanitize(q.Text))
		if len(q.Options) > 0 {
			autoWords(w, "     ", "choices: "+sanitize(strings.Join(q.Options, " | ")))
		}
		autoWords(w, "     ", fmt.Sprintf("default: %s; answer it with --answer %s=VALUE", sanitize(q.Default), sanitize(q.ID)))
	}
	fmt.Fprintf(w, "Next: ks cruise pipeline answer %s --accept-defaults   or   --answer ID=VALUE   or   --stop\n", rec.ID)
}

// askAtTerminal reads one answer for each question: Enter keeps the default, a number picks a
// choice, and any other text is the answer. An answer that says stop ends the plan.
func askAtTerminal(rec plPlanRec) map[string]string {
	r := bufio.NewReader(os.Stdin)
	fmt.Fprintf(os.Stderr, "The planner asks %s before it plans. Press Enter to keep the answer in brackets; answer stop to end the plan.\n", questionCount(len(rec.Questions), "question"))
	answers := map[string]string{}
	for i, q := range rec.Questions {
		fmt.Fprintf(os.Stderr, "\n%d. %s\n", i+1, sanitize(q.Text))
		for j, o := range q.Options {
			fmt.Fprintf(os.Stderr, "   %d) %s\n", j+1, sanitize(o))
		}
		fmt.Fprintf(os.Stderr, "   answer [%s]: ", sanitize(q.Default))
		line, err := r.ReadString('\n')
		line = strings.TrimSpace(line)
		if err != nil && line == "" {
			fail(&cliError{Code: exitUsage, Kind: "answers_not_read", Message: "no answer could be read from the terminal, so the plan still waits and nothing was sent",
				NextAction: "ks cruise pipeline answer " + rec.ID})
		}
		if n, e := strconv.Atoi(line); e == nil && n >= 1 && n <= len(q.Options) {
			line = q.Options[n-1]
		}
		if line != "" {
			answers[q.ID] = line
		}
	}
	return answers
}

// answerPlan sends the answers (or the stop) for a plan that is waiting, from the flags, from a
// terminal, or, with neither, stops with exit 7 and the plan's id. It returns the plan's record
// once it is no longer planning (or at once with noWait).
func answerPlan(cr hostedCreds, rec plPlanRec, given plAnswerGiven, noWait bool) (plPlanRec, json.RawMessage) {
	known := map[string]bool{}
	var ids []string
	for _, q := range rec.Questions {
		known[q.ID] = true
		ids = append(ids, q.ID)
	}
	for k := range given.Answers {
		if !known[k] {
			fail(&cliError{Code: exitUsage, Kind: "usage", Message: fmt.Sprintf("the plan asked no question %q (it asked: %s); nothing was sent and the plan still waits", k, strings.Join(ids, ", ")),
				NextAction: "ks cruise pipeline show " + rec.ID})
		}
	}
	var body map[string]any
	switch {
	case given.Stop:
		body = map[string]any{"stop": true}
	case given.any():
		body = map[string]any{"answers": given.Answers}
	case !out.noInput && stdinIsTerminal():
		body = map[string]any{"answers": askAtTerminal(rec)}
	default:
		fail(&cliError{Code: exitNeedsAnswers, Kind: "plan_needs_answers", WorkStarted: workYes,
			Message:    fmt.Sprintf("plan %s is waiting for your answers to %s, and none could be asked for here (there is no terminal); the plan keeps waiting for 30 minutes and nothing is built", rec.ID, questionCount(len(rec.Questions), "question")),
			NextAction: fmt.Sprintf("ks cruise pipeline answer %s --accept-defaults   (or --answer ID=VALUE for each question, or --stop)", rec.ID),
			Detail:     planQuestionsDetail{PlanID: rec.ID, Questions: rec.Questions}})
	}
	var env draftEnvelope
	if err := plPost(cr, pipelinesRoute+"/plan/"+url.PathEscape(rec.ID)+"/answers", body, &env); err != nil {
		die(err)
	}
	var next plPlanRec
	if err := json.Unmarshal(env.Data, &next); err != nil || next.ID == "" {
		die(fmt.Errorf("the control plane answered with a plan this client could not read"))
	}
	if next.State == "planning" && !noWait {
		return waitPipelinePlan(cr, next, env.Data)
	}
	return next, env.Data
}

// hostedCruisePipelineAnswer is ks cruise pipeline answer PLAN: answer the questions of a plan that
// is waiting, then read the plan until it is a draft.
func hostedCruisePipelineAnswer(cr hostedCreds, inv *Invocation) {
	id := strings.TrimSpace(inv.Arg(0))
	if !strings.HasPrefix(id, "ppl_") {
		fail(&cliError{Code: exitUsage, Kind: "usage", Message: fmt.Sprintf("name the plan that is waiting (its id starts with ppl_; got %q); nothing was sent", id),
			NextAction: "ks cruise pipeline list"})
	}
	given := plAnswerFlags(inv)
	var env draftEnvelope
	if err := hostedCall(cr, "GET", pipelinesRoute+"/plan/"+url.PathEscape(id), nil, &env); err != nil {
		die(err)
	}
	var rec plPlanRec
	if err := json.Unmarshal(env.Data, &rec); err != nil || rec.ID == "" {
		die(fmt.Errorf("the control plane answered with a plan this client could not read"))
	}
	if rec.State != "asking" {
		fail(&cliError{Code: exitConflict, Kind: "plan_not_asking",
			Message:    fmt.Sprintf("plan %s is not waiting for answers (it is %s); nothing was sent", rec.ID, firstNonEmpty(rec.State, "unknown")),
			NextAction: "ks cruise pipeline show " + rec.ID})
	}
	rec, raw := answerPlan(cr, rec, given, inv.Bool("no-wait"))
	finishPlan(cr, rec, raw)
}
