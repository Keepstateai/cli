// cruise_pipeline: ks cruise pipeline, a long task as stages, each with a
// model and its own budget, run one at a time. The person says what they want
// and how careful it should be, reads the plan the service suggests, and
// approves it once by its digest; the whole plan is then locked. A stage that
// does not finish pauses and asks: retry it or stop. Every verb here is a
// route the console's Pipelines screen calls too.
package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const pipelinesRoute = "/api/v2/pipelines"

type plArtifact struct {
	Path     string   `json:"path"`
	MinBytes int64    `json:"min_bytes"`
	MaxBytes int64    `json:"max_bytes"`
	Headings []string `json:"headings"`
}

type plStage struct {
	Index         int    `json:"index"`
	Title         string `json:"title"`
	Goal          string `json:"goal"`
	Harness       string `json:"harness"`
	Model         string `json:"model"`
	State         string `json:"state"`
	HoldMicroUSD  int64  `json:"hold_microusd"`
	SpentMicroUSD int64  `json:"spent_microusd"`
	SpentBasis    string `json:"spent_basis"`
	Attempts      int    `json:"jobs"`
	JobAttempts   int    `json:"attempts"`
	Verdict       string `json:"verdict"`
	JobID         string `json:"job_id"`
	Reason        string `json:"reason"`
	Role          string `json:"role"`
	Acceptance    string `json:"acceptance"`
	Note          string `json:"note"`
	HeldOut       bool   `json:"held_out"`
	// what the service says of a step also judged by hidden tests, and of one
	// whose result a person accepted; absent from an older service
	UnseenTests      string       `json:"unseen_tests,omitempty"`
	AcceptedByPerson string       `json:"accepted_by_person,omitempty"`
	Ladder           []string     `json:"ladder"`
	Artifacts        []plArtifact `json:"artifacts"`
	Failure          *plFailure   `json:"failure"`
}

type plReceiptStage struct {
	Index         int    `json:"index"`
	JobID         string `json:"job_id"`
	ReceiptSHA256 string `json:"receipt_sha256"`
	SpentMicroUSD int64  `json:"spent_microusd"`
}

type plReceipt struct {
	Stages        []plReceiptStage `json:"stages"`
	SpentMicroUSD int64            `json:"spent_microusd"`
	NotChecked    []string         `json:"not_checked"`
	Seal          string           `json:"seal"`
	SHA256        string           `json:"sha256"`
}

type plView struct {
	ID            string         `json:"id"`
	State         string         `json:"state"`
	Goal          string         `json:"goal"`
	CapMicroUSD   int64          `json:"cap_microusd"`
	SpentMicroUSD int64          `json:"spent_microusd"`
	SpentBasis    string         `json:"spent_basis"`
	PlanSHA       string         `json:"plan_sha"`
	CurrentStage  int            `json:"current_stage"`
	Question      string         `json:"question"`
	Stages        []plStage      `json:"stages"`
	Receipt       *plReceipt     `json:"receipt"`
	ApprovedAt    string         `json:"approved_at"`
	Level         string         `json:"level"`
	Planner       map[string]any `json:"planner"`
	NotChecked    []string       `json:"not_checked"`
	Stop          *endRecord     `json:"stop"`
}

// endRecord is who ended a pipeline or a job, why and when, in the service's own words.
type endRecord struct {
	By    string `json:"by"`
	Code  string `json:"code"`
	Words string `json:"words"`
	At    string `json:"at"`
}

// endLine says an ending as the service worded it, with its time when it has one.
func endLine(e *endRecord) string {
	if e == nil || strings.TrimSpace(e.Words) == "" {
		return ""
	}
	t := strings.TrimSpace(e.Words)
	if len(e.At) >= 16 {
		t += " When: " + e.At[:10] + " " + e.At[11:16] + " UTC."
	}
	return t
}

// plPlanRec is the record of a plan being made in the background.
type plPlanRec struct {
	ID         string       `json:"id"`
	State      string       `json:"state"`
	PipelineID string       `json:"pipeline_id"`
	Code       string       `json:"code"`
	Message    string       `json:"message"`
	Questions  []plQuestion `json:"questions"`
	Offer      *plOffer     `json:"offer"`
}

func decodePipeline(raw json.RawMessage) (*plView, error) {
	var v plView
	if err := json.Unmarshal(raw, &v); err != nil || v.ID == "" {
		return nil, fmt.Errorf("the control plane answered with a pipeline this client could not read")
	}
	return &v, nil
}

func fetchPipeline(cr hostedCreds, id string) (*plView, json.RawMessage) {
	var env draftEnvelope
	if err := hostedCall(cr, "GET", pipelinesRoute+"/"+url.PathEscape(id), nil, &env); err != nil {
		die(err)
	}
	v, err := decodePipeline(env.Data)
	if err != nil {
		die(err)
	}
	return v, env.Data
}

// plStateWords is a pipeline's state as the person reads it.
func plStateWords(s string) string {
	switch s {
	case "draft":
		return "plan ready to read"
	case "running":
		return "running"
	case "review":
		return "waiting for you"
	case "accepted":
		return "finished"
	case "stopped":
		return "stopped"
	}
	return "in progress"
}

func plStageWords(s string) string {
	switch s {
	case "waiting":
		return "waiting"
	case "starting":
		return "starting"
	case "running":
		return "running"
	case "passed":
		return "passed its checks"
	case "review":
		return "needs your answer"
	case "stopped":
		return "stopped"
	}
	return s
}

// plLevelWords is what each level of the slider means, in the words the console uses.
var plLevelWords = map[string]string{
	"low":    "1 to 3 stages on the cheapest models; each stage must pass the project's own tests",
	"medium": "3 to 5 stages with a QA stage; each stage must pass the project's own tests and its build",
	"high":   "4 to 6 stages with a review stage and a QA stage on stronger models; tests the agent does not see judge its code steps too",
	"max":    "5 to 8 stages on the strongest models for design, architecture and review; tests the agent does not see judge its code steps too",
}

// plMinCap is the least cap a level can be planned inside.
var plMinCap = map[string]int64{"low": 400000, "medium": 1200000, "high": 1600000, "max": 2000000}

// plDollars reads a cap typed as dollars ("5", "$5", "5.25") into micro-dollars.
func plDollars(s string) (int64, bool) {
	t := strings.TrimPrefix(strings.TrimSpace(s), "$")
	whole, frac, _ := strings.Cut(t, ".")
	if whole == "" || len(whole) > 5 || len(frac) > 2 {
		return 0, false
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || w < 0 {
		return 0, false
	}
	var f int64
	if frac != "" {
		fv, err := strconv.ParseInt(frac, 10, 64)
		if err != nil || fv < 0 {
			return 0, false
		}
		f = fv
		if len(frac) == 1 {
			f *= 10
		}
	}
	return w*1_000_000 + f*10_000, true
}

func plMoney(v int64) string { return autoMoney(v) }

// printPipeline writes the pipeline for reading: where it stands, the stages
// with model, budget and what done means, what is not checked, and the spend
// against the cap.
func printPipeline(w io.Writer, v *plView) {
	fmt.Fprintf(w, "pipeline %s  %s\n", v.ID, strings.ToUpper(plStateWords(v.State)))
	fmt.Fprintln(w, "  goal:")
	autoWords(w, "    ", v.Goal)
	if v.Level != "" {
		autoWords(w, "  ", fmt.Sprintf("level %s: %s.", v.Level, plLevelWords[v.Level]))
	}
	for i, s := range v.Stages {
		line := fmt.Sprintf("%d. %s", i+1, s.Title)
		if s.Role != "" {
			line += " (" + s.Role + ")"
		}
		if v.State != "draft" {
			line += "  " + plStageWords(s.State)
		}
		fmt.Fprintln(w, "  "+sanitize(line))
		models := s.Ladder
		if len(models) == 0 && s.Model != "" {
			models = []string{s.Model}
		}
		meta := "model " + strings.Join(models, ", then ") + "; budget up to " + plMoney(s.HoldMicroUSD)
		switch {
		case s.SpentBasis == "unavailable":
			meta += "; spend not available"
		case s.SpentBasis != "none" && s.SpentBasis != "":
			meta += "; spent " + plMoney(s.SpentMicroUSD)
		}
		if s.Attempts > 1 {
			meta += fmt.Sprintf("; attempt %d", s.Attempts)
		}
		if s.JobAttempts > 0 {
			meta += fmt.Sprintf("; %d model attempt", s.JobAttempts)
			if s.JobAttempts > 1 {
				meta += "s"
			}
		}
		if s.Verdict != "" {
			meta += "; verdict " + s.Verdict
		}
		autoWords(w, "     ", meta)
		if s.Goal != "" {
			autoWords(w, "     ", s.Goal)
		}
		if s.Acceptance != "" {
			autoWords(w, "     ", "done when: "+strings.TrimRight(strings.TrimSpace(s.Acceptance), ". ")+". The agent saying it is done counts for nothing.")
		}
		for _, a := range s.Artifacts {
			t := "it must leave " + a.Path
			if len(a.Headings) > 0 {
				t += " with the headings " + strings.Join(a.Headings, ", ")
			}
			autoWords(w, "     ", t)
		}
		switch {
		case s.UnseenTests != "":
			autoWords(w, "     ", s.UnseenTests)
		case s.HeldOut:
			autoWords(w, "     ", "this step is also judged by tests the agent does not see")
		}
		if s.AcceptedByPerson != "" {
			autoWords(w, "     ", s.AcceptedByPerson)
		}
		if s.State == "review" && s.Reason != "" {
			autoWords(w, "     ", s.Reason)
		}
		if s.JobID != "" {
			autoWords(w, "     ", "job "+s.JobID+"  ks cruise status "+s.JobID)
		}
	}
	if len(v.Stages) > 0 {
		fmt.Fprintln(w, "  what cannot be checked:")
		autoWords(w, "    ", "- a stage passes when its locked checks pass on its result; nothing beyond those checks is looked at")
		for _, t := range v.NotChecked {
			autoWords(w, "    ", "- "+t)
		}
	}
	spend := "spent " + plMoney(v.SpentMicroUSD) + " of the " + plMoney(v.CapMicroUSD) + " cap"
	if v.SpentBasis == "unavailable" {
		spend = "spend not available right now; the cap is " + plMoney(v.CapMicroUSD)
	} else if v.SpentBasis == "worst_case_where_not_reconciled" {
		spend += " (counted at the most where a stage is not yet measured)"
	}
	if v.State == "draft" {
		spend = "most it can spend: " + plMoney(v.CapMicroUSD) + " (a stage that would not fit is not started; it stops and asks)"
	}
	autoWords(w, "  ", spend)
	if v.State == "draft" && v.Planner != nil {
		if m, _ := v.Planner["model"].(string); m != "" {
			autoWords(w, "  ", "planned by "+m+"; planning is free to you.")
		}
	}
	if v.State == "review" && v.Question != "" {
		autoWords(w, "  ", v.Question)
	}
	if v.State == "stopped" {
		if l := endLine(v.Stop); l != "" {
			autoWords(w, "  ", l)
		}
	}
	if v.Receipt != nil {
		fmt.Fprintf(w, "  receipt summary %s\n", short(v.Receipt.SHA256))
		for _, s := range v.Receipt.Stages {
			autoWords(w, "    ", fmt.Sprintf("stage %d: job %s, receipt %s, spent %s", s.Index+1, s.JobID, short(s.ReceiptSHA256), plMoney(s.SpentMicroUSD)))
		}
		for _, t := range v.Receipt.NotChecked {
			autoWords(w, "  ", t+".")
		}
		if v.Receipt.Seal != "" {
			autoWords(w, "  ", v.Receipt.Seal+".")
		}
	}
}

func finishPipelineShow(v *plView, raw json.RawMessage) {
	emit(raw, func() {
		printPipeline(os.Stdout, v)
		switch v.State {
		case "draft":
			outf("Next: ks cruise pipeline approve %s   (it names the plan digest %s)\n", v.ID, short(v.PlanSHA))
		case "running":
			outf("Next: ks cruise pipeline show %s --watch\n", v.ID)
		case "review":
			outf("Next: ks cruise pipeline retry %s   or   ks cruise pipeline stop %s\n", v.ID, v.ID)
		}
	})
}

// ---- plan ----------------------------------------------------------------------------------

func hostedCruisePipelinePlan(cr hostedCreds, inv *Invocation) {
	goal := strings.TrimSpace(inv.Str("goal"))
	if goal == "" {
		fail(&cliError{Code: exitUsage, Kind: "usage", Message: "say what you want in a few sentences with --goal; nothing was started", NextAction: `ks cruise pipeline plan --goal "..." [--level medium] [--cap 5]`})
	}
	level := "medium"
	if inv.Set("level") {
		level = strings.ToLower(strings.TrimSpace(inv.Str("level")))
	}
	if _, ok := plLevelWords[level]; !ok {
		fail(&cliError{Code: exitUsage, Kind: "usage", Message: fmt.Sprintf("--level is low, medium, high or max (got %q); nothing was started", level)})
	}
	capMicro := map[string]int64{"low": 2_000_000, "medium": 5_000_000, "high": 10_000_000, "max": 20_000_000}[level]
	if inv.Set("cap") {
		c, ok := plDollars(inv.Str("cap"))
		if !ok {
			fail(&cliError{Code: exitUsage, Kind: "usage", Message: fmt.Sprintf("--cap is the most the whole pipeline may spend, in dollars (got %q); nothing was started", inv.Str("cap"))})
		}
		capMicro = c
	}
	if capMicro < plMinCap[level] {
		fail(&cliError{Code: exitUsage, Kind: "usage", Message: fmt.Sprintf("the %s level needs a cap of at least %s; nothing was started", level, plMoney(plMinCap[level]))})
	}
	if inv.Set("dir") && inv.Set("draft") {
		fail(&cliError{Code: exitUsage, Kind: "usage", Message: "name the files with --dir or --draft, not both; nothing was started"})
	}
	// this client can answer the planner's questions (at a terminal, with --answer or --accept-defaults, or
	// later with ks cruise pipeline answer), so it says so; a plan that is clear asks nothing
	body := map[string]any{"goal": goal, "level": level, "cap_microusd": capMicro, "ask_questions": true}
	givenAnswers := plAnswerFlags(inv)
	switch {
	case inv.Set("draft"):
		body["draft_id"] = strings.TrimSpace(inv.Str("draft"))
	case inv.Set("dir"):
		body["workspace_b64"] = packPipelineFiles(inv.Str("dir"))
	default:
		body["new_project"] = true
	}
	var env draftEnvelope
	if err := plPost(cr, pipelinesRoute+"/plan", body, &env); err != nil {
		die(err)
	}
	var rec plPlanRec
	if err := json.Unmarshal(env.Data, &rec); err != nil || rec.ID == "" {
		die(fmt.Errorf("the control plane answered with a plan this client could not read"))
	}
	if inv.Bool("no-wait") && rec.State == "planning" {
		emit(env.Data, func() {
			outf("planning %s started; it takes a minute or two and is free to you\nNext: ks cruise pipeline show %s\n", rec.ID, rec.ID)
		})
		return
	}
	rec, raw := waitPipelinePlan(cr, rec, env.Data)
	if rec.State == "asking" {
		rec, raw = answerPlan(cr, rec, givenAnswers, inv.Bool("no-wait"))
	} else if givenAnswers.any() {
		progress("the planner had no questions, so --answer and --accept-defaults were not needed")
	}
	finishPlan(cr, rec, raw)
}

// plTries is how many times one plan request is sent, always with the same
// key and the same body, so the service answers a repeat with the plan it
// already made and never makes a second (each plan is one of three free ones
// a day).
const plTries = 3

// plRetryDelay is the wait before the next try (KS_PLAN_RETRY_MS shortens it for a test).
func plRetryDelay(try int) time.Duration {
	if v := os.Getenv("KS_PLAN_RETRY_MS"); v != "" {
		if ms, err := strconv.Atoi(v); err == nil && ms >= 0 {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return time.Duration(try) * 2 * time.Second
}

// plPost sends the plan request with one idempotency key, kept in the local
// operation record before anything is sent, and reads the 202 itself: the
// answer is the plan's record, which waitPipelinePlan reads again by its id,
// not an operation record to wait for. A reply that was lost (the network,
// a 5xx, a 429 that is not a refusal) is answered by sending the same request
// again under the same key; a refusal the service made before doing anything is
// final. When every try is lost it says so and what to check.
func plPost(cr hostedCreds, path string, body any, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	key := newIdempotencyKey()
	if err := recordOperation(localOp{Key: key, Method: "POST", Path: path, BodySHA: sha256Hex(raw), CTL: cr.CTL, CreatedAt: time.Now().UTC().Format(time.RFC3339)}); err != nil {
		return fmt.Errorf("could not record the operation locally before sending it (%v); nothing was sent", err)
	}
	var last string
	for try := 1; try <= plTries; try++ {
		resp, answer, err := doBounded(cr, "POST", path, map[string]string{"Idempotency-Key": key}, raw)
		switch {
		case err != nil:
			last = sanitize(err.Error())
		case resp.StatusCode/100 == 2:
			if out != nil && len(answer) > 0 {
				if err := json.Unmarshal(answer, out); err != nil {
					return fmt.Errorf("the control plane answered with a plan this client could not read")
				}
			}
			return nil
		case definiteRefusal(resp, answer):
			return hostedError("POST", path, resp, answer)
		case resp.StatusCode/100 == 4 && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusRequestTimeout:
			return hostedError("POST", path, resp, answer)
		default:
			last = sanitize(hostedError("POST", path, resp, answer).Error())
		}
		if try < plTries {
			progress("the answer to the plan request was lost (%s); asking again under the same key (try %d of %d)", last, try+1, plTries)
			time.Sleep(plRetryDelay(try))
		}
	}
	fail(&cliError{Code: exitTemporary, Kind: "outcome_unknown", WorkStarted: workUnknown, OperationID: key,
		Message:    fmt.Sprintf("the plan request got no usable answer in %d tries (%s); it was sent each time with the same key, so at most one plan was made, and it may have been", plTries, last),
		NextAction: "ks cruise pipeline list to see whether a plan was made, or ks operation show " + key})
	return nil
}

// packPipelineFiles packs a folder the way a Cruise job's files are packed
// and returns it as the base64 the plan route takes.
func packPipelineFiles(dir string) string {
	path, _, _, _, err := packFolder(dir, nil)
	if err != nil {
		die(err)
	}
	defer os.Remove(path)
	raw, err := os.ReadFile(path)
	if err != nil {
		die(err)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

// waitPipelinePlan polls the plan's record until it is a draft or says why not.
func waitPipelinePlan(cr hostedCreds, rec plPlanRec, raw json.RawMessage) (plPlanRec, json.RawMessage) {
	deadline := time.Now().Add(20 * time.Minute)
	shown := false
	for rec.State == "planning" && time.Now().Before(deadline) {
		if !shown {
			progress("planning %s: the planner is splitting your goal into stages; this takes a minute or two", rec.ID)
			shown = true
		}
		time.Sleep(plPollEvery)
		var env draftEnvelope
		if err := hostedCall(cr, "GET", pipelinesRoute+"/plan/"+url.PathEscape(rec.ID), nil, &env); err != nil {
			die(err)
		}
		raw = env.Data
		if err := json.Unmarshal(raw, &rec); err != nil {
			die(fmt.Errorf("the control plane answered with a plan this client could not read"))
		}
	}
	return rec, raw
}

// plPollEvery is how often a plan being made is read; a test shortens it.
var plPollEvery = 3 * time.Second

func finishPlan(cr hostedCreds, rec plPlanRec, raw json.RawMessage) {
	switch rec.State {
	case "drafted":
		if rec.PipelineID == "" {
			die(fmt.Errorf("the control plane answered with a plan that names no pipeline"))
		}
		v, vraw := fetchPipeline(cr, rec.PipelineID)
		finishPipelineShow(v, vraw)
	case "planning":
		emit(raw, func() {
			outf("plan %s is still being made; ks cruise pipeline show %s reads it again\n", rec.ID, rec.ID)
		})
	case "asking":
		// a plan read later (show) that is still waiting: say what it asks and how to answer
		emit(raw, func() { printPlanQuestions(os.Stdout, rec) })
	case "stopped":
		emit(raw, func() {
			outf("%s\n", sanitize(firstNonEmpty(rec.Message, "Stopped, as you asked. Nothing was built and nothing more was spent.")))
		})
	default:
		msg := rec.Message
		if msg == "" {
			msg = "the plan could not be made, and nothing was started"
		}
		next := `ks cruise pipeline plan --goal "..." --level medium`
		if rec.State == "declined" && rec.Offer != nil && rec.Offer.Command != "" {
			next = sanitize(rec.Offer.Command)
		}
		fail(&cliError{Code: exitConflict, Kind: firstNonEmpty(rec.Code, "plan_failed"), Message: sanitize(msg), NextAction: next})
	}
}

// ---- another plan of a draft -----------------------------------------------------------

// hostedCruisePipelineAnother asks for another plan of a draft. The draft stays
// as it is; the service links the two and approving either discards the other.
func hostedCruisePipelineAnother(cr hostedCreds, inv *Invocation) {
	id := strings.TrimSpace(inv.Arg(0))
	wish := strings.TrimSpace(inv.Str("wish"))
	if wish == "" {
		fail(&cliError{Code: exitUsage, Kind: "usage", Message: "say what should be different with --wish; nothing was asked", NextAction: `ks cruise pipeline another ` + id + ` --wish "..."`})
	}
	body := map[string]any{"wish": wish}
	if inv.Bool("pay") {
		body["pay"] = true
	}
	var env draftEnvelope
	if err := plPost(cr, pipelinesRoute+"/"+url.PathEscape(id)+"/another-plan", body, &env); err != nil {
		die(err)
	}
	var rec plPlanRec
	if err := json.Unmarshal(env.Data, &rec); err != nil || rec.ID == "" {
		die(fmt.Errorf("the control plane answered with a plan this client could not read"))
	}
	if inv.Bool("no-wait") && rec.State == "planning" {
		emit(env.Data, func() {
			outf("planning %s started; it takes a minute or two\nNext: ks cruise pipeline show %s\n", rec.ID, rec.ID)
		})
		return
	}
	rec, raw := waitPipelinePlan(cr, rec, env.Data)
	if rec.State == "drafted" && !out.json {
		outf("The plan before it (%s) stays until you approve one; approving either discards the other.\n\n", sanitize(id))
	}
	finishPlan(cr, rec, raw)
}

// ---- create (a hand-written plan) -----------------------------------------------------------

func hostedCruisePipelineCreate(cr hostedCreds, inv *Invocation) {
	raw, err := os.ReadFile(inv.Str("from"))
	if err != nil {
		fail(&cliError{Code: exitUsage, Kind: "usage", Message: fmt.Sprintf("--from %s could not be read (%v); nothing was recorded", inv.Str("from"), sanitize(err.Error()))})
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil || body["goal"] == nil || body["stages"] == nil {
		fail(&cliError{Code: exitUsage, Kind: "usage", Message: "--from is a JSON file with a goal, cap_microusd and stages; nothing was recorded"})
	}
	if !inv.Set("dir") {
		fail(&cliError{Code: exitUsage, Kind: "usage", Message: "name the first stage's files with --dir; nothing was recorded"})
	}
	body["workspace_b64"] = packPipelineFiles(inv.Str("dir"))
	var env draftEnvelope
	if err := hostedMutate(cr, "POST", pipelinesRoute, body, &env); err != nil {
		die(err)
	}
	v, err := decodePipeline(env.Data)
	if err != nil {
		die(err)
	}
	finishPipelineShow(v, env.Data)
}

// ---- list, show -----------------------------------------------------------------------------

func hostedCruisePipelineList(cr hostedCreds, inv *Invocation) {
	var env struct {
		Data struct {
			Items []json.RawMessage `json:"items"`
		} `json:"data"`
	}
	if err := hostedCall(cr, "GET", pipelinesRoute, nil, &env); err != nil {
		die(err)
	}
	emit(map[string]any{"pipelines": env.Data.Items, "count": len(env.Data.Items)}, func() {
		sc := listScreen{Title: "Cruise pipelines", Detail: listCount(len(env.Data.Items), "pipeline", "pipelines"),
			Cols: []Col{{Title: "Pipeline"}, {Title: "State"}, {Title: "Spent"}, {Title: "Goal", Wrap: true, Second: true}}}
		for _, it := range env.Data.Items {
			v, err := decodePipeline(it)
			if err != nil {
				die(err)
			}
			spent := plMoney(v.SpentMicroUSD) + " of " + plMoney(v.CapMicroUSD)
			if v.SpentBasis == "unavailable" {
				spent = "not available"
			}
			sc.Rows = append(sc.Rows, []string{v.ID, plStateWords(v.State), spent, sanitize(v.Goal)})
		}
		if len(env.Data.Items) == 0 {
			sc.Empty = "There are no pipelines yet. Ask for a plan for a goal."
			sc.Next = []string{`ks cruise pipeline plan --goal "..." --level medium`}
		}
		o, _ := cmdUI()
		o.List(sc)
	})
}

func hostedCruisePipelineShow(cr hostedCreds, inv *Invocation) {
	id := inv.Arg(0)
	// a plan still being made is read by its own id
	if strings.HasPrefix(id, "ppl_") {
		var env draftEnvelope
		if err := hostedCall(cr, "GET", pipelinesRoute+"/plan/"+url.PathEscape(id), nil, &env); err != nil {
			die(err)
		}
		var rec plPlanRec
		if err := json.Unmarshal(env.Data, &rec); err != nil || rec.ID == "" {
			die(fmt.Errorf("the control plane answered with a plan this client could not read"))
		}
		if inv.Bool("watch") {
			rec, env.Data = waitPipelinePlan(cr, rec, env.Data)
		}
		finishPlan(cr, rec, env.Data)
		return
	}
	v, raw := fetchPipeline(cr, id)
	if inv.Bool("watch") {
		deadline := time.Now().Add(6 * time.Hour)
		last := ""
		for v.State == "running" && time.Now().Before(deadline) {
			line := fmt.Sprintf("stage %d of %d, spent %s of %s", v.CurrentStage+1, len(v.Stages), plMoney(v.SpentMicroUSD), plMoney(v.CapMicroUSD))
			if line != last {
				progress("%s", line)
				last = line
			}
			time.Sleep(plPollEvery + 2*time.Second)
			v, raw = fetchPipeline(cr, id)
		}
	}
	finishPipelineShow(v, raw)
}

// ---- approve, retry, stop ---------------------------------------------------------------------

func hostedCruisePipelineApprove(cr hostedCreds, inv *Invocation) {
	v, _ := fetchPipeline(cr, inv.Arg(0))
	if v.State != "draft" {
		if v.ApprovedAt != "" && v.State != "stopped" {
			outf("pipeline %s is approved already and is %s; ks cruise pipeline show %s\n", v.ID, plStateWords(v.State), v.ID)
			return
		}
		fail(&cliError{Code: exitConflict, Kind: "pipeline_state", Message: fmt.Sprintf("pipeline %s is %s; only a plan that is ready to read can be approved, and nothing was approved", v.ID, plStateWords(v.State)),
			NextAction: "ks cruise pipeline show " + v.ID})
	}
	if v.PlanSHA == "" {
		die(fmt.Errorf("the control plane answered with a plan that has no digest, so nothing was approved"))
	}
	printPipeline(os.Stderr, v)
	given := strings.ToLower(strings.TrimSpace(inv.Str("confirm")))
	want := strings.ToLower(v.PlanSHA)
	matches := func(s string) bool {
		s = strings.ToLower(strings.TrimSpace(s))
		return s == want || (len(s) == 12 && s == short(want))
	}
	switch {
	case given != "":
		if !matches(given) {
			fail(&cliError{Code: exitUsage, Kind: "confirmation_mismatch", Message: fmt.Sprintf("--confirm %q is not the digest of this plan (%s); nothing was approved", given, short(want))})
		}
	case out.noInput || !stdinIsTerminal():
		fail(&cliError{Code: exitUsage, Kind: "confirmation_required",
			Message:    "an approval is confirmed by the plan's digest and none was given; --yes does not approve a pipeline, and nothing was approved",
			NextAction: fmt.Sprintf("ks cruise pipeline approve %s --confirm %s", v.ID, short(want))})
	default:
		fmt.Fprintf(os.Stderr, "type the plan digest (%s) to lock this plan and start it, or anything else to stop: ", short(want))
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if !matches(line) {
			fail(&cliError{Code: exitUsage, Kind: "confirmation_declined", Message: "the digest was not confirmed; nothing was approved"})
		}
	}
	var env draftEnvelope
	if err := hostedMutate(cr, "POST", pipelinesRoute+"/"+url.PathEscape(v.ID)+"/approve", map[string]any{"plan_sha": v.PlanSHA}, &env); err != nil {
		die(err)
	}
	after, err := decodePipeline(env.Data)
	if err != nil {
		die(err)
	}
	emit(env.Data, func() {
		outf("approved %s: the whole plan is locked under digest %s and stage 1 is starting\n", after.ID, short(v.PlanSHA))
		outf("Next: ks cruise pipeline show %s --watch\n", after.ID)
	})
}

func hostedCruisePipelineDecide(action string) func(cr hostedCreds, inv *Invocation) {
	return func(cr hostedCreds, inv *Invocation) {
		id := inv.Arg(0)
		if action == "retry" && strings.TrimSpace(inv.Str("goal")) != "" {
			retryWithGoal(cr, id, inv.Str("goal"))
			return
		}
		if action == "stop" {
			// a pipeline that is running or waiting on you is ended only by naming it; a draft discards without
			if v, _ := fetchPipeline(cr, id); v.State == "running" || v.State == "review" {
				confirmByID(v.ID, inv.Str("confirm"), "stopping pipeline", "nothing was stopped")
			}
		}
		var env draftEnvelope
		if err := hostedMutate(cr, "POST", pipelinesRoute+"/"+url.PathEscape(id)+"/decide", map[string]any{"action": action}, &env); err != nil {
			die(err)
		}
		v, err := decodePipeline(env.Data)
		if err != nil {
			die(err)
		}
		emit(env.Data, func() {
			if action == "retry" {
				outf("retrying the stage that needed you; pipeline %s is %s\nNext: ks cruise pipeline show %s --watch\n", v.ID, plStateWords(v.State), v.ID)
				return
			}
			outf("stopped %s; nothing more runs, and what the stages already spent still counts\n", v.ID)
		})
	}
}
