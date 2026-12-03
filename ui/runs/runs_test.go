package runs

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zummed/corbie/client"
	"github.com/zummed/corbie/client/cli"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/runner"
	"github.com/zummed/corbie/store"
	"github.com/zummed/corbie/ui/drawing"
	"github.com/zummed/corbie/ui/page"

	_ "github.com/zummed/corbie/machine/agent"
	_ "github.com/zummed/corbie/machine/flow"
	_ "github.com/zummed/corbie/machine/statechart"
)

// A test's runs run their jobs in processes of this test binary, as a
// runner runs them in processes of the corbie binary.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == runner.JobArg {
		runner.JobMain()
		return
	}
	os.Exit(m.Run())
}

var at = time.Date(2026, 10, 15, 10, 0, 0, 0, time.UTC)

func newRun(id, machine, kind, status string, started, ended time.Duration, more func(*client.Run)) *client.Run {
	r := &client.Run{ID: id, Machine: machine, Type: kind, Status: status, Step: 1, Started: at.Add(-started)}
	if ended != 0 {
		r.Ended = at.Add(-ended)
	}
	if more != nil {
		more(r)
	}
	return r
}

func noSteps(*client.Run) *client.State { return nil }

func lineNames(s section) []string {
	var out []string
	for _, l := range s.Lines {
		out = append(out, l.Name+l.Key)
	}
	return out
}

// partsOf reads the parts a page carries for its script to draw, by name.
func partsOf(t *testing.T, body string) map[string]jsontext.Value {
	t.Helper()
	m := regexp.MustCompile(`(?s)<script type="application/json" id="parts">(.*?)</script>`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("the page carries no parts:\n%s", body)
	}
	var parts map[string]jsontext.Value
	if err := json.Unmarshal([]byte(m[1]), &parts); err != nil {
		t.Fatal(err)
	}
	return parts
}

// decoded reads a value the UI sent as JSON.
func decoded[T any](t *testing.T, data []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("%v:\n%s", err, data)
	}
	return v
}

// partOf reads one part of a page.
func partOf[T any](t *testing.T, parts map[string]jsontext.Value, id string) T {
	t.Helper()
	data, ok := parts[id]
	if !ok {
		t.Fatalf("the page has no part %s", id)
	}
	return decoded[T](t, data)
}

// The parts of a run's page, as the page reads them.
type (
	stepsPart struct {
		Ended bool
		Rows  []stepRow
		Count int
	}
	waitsPart struct {
		ID          string
		Ended       bool
		Waits       []wait
		Reply, Send bool
	}
	summaryPart struct {
		ID, Title, Address, At, Location, Cancel string
		Defined                                  *definedAt
	}
)

// allRows gives every row, each group's rows after the row that starts it.
func allRows(rows []stepRow) []stepRow {
	var out []stepRow
	for _, r := range rows {
		out = append(out, r)
		if r.Group != nil {
			out = append(out, allRows(r.Group.Rows)...)
		}
	}
	return out
}

// saying gives the rows that say text, and whether the name is bold in one
// of them.
func saying(rows []stepRow, text, bold string) (found, named bool) {
	for _, r := range allRows(rows) {
		if !strings.Contains(r.Said(), text) {
			continue
		}
		found = true
		named = named || bold == "" || slices.ContainsFunc(r.What, func(w word) bool { return w.Bold && w.Text == bold })
	}
	return found, named
}

// marked gives the names of a statechart's states marked now, and whether
// a transition is marked taken.
func marked(s *drawing.Scene) (now []string, taken bool) {
	if s == nil || s.Chart == nil {
		return nil, false
	}
	for _, st := range s.Chart.States {
		if st.Mark == "now" {
			now = append(now, st.Name)
		}
	}
	return now, slices.ContainsFunc(s.Chart.Rules, func(r drawing.Rule) bool { return r.Taken })
}

func Test_ui_runs_list_roots_by_section(t *testing.T) {
	runs := []*client.Run{
		newRun("a-client/01", "grouse", "statechart", "cancelled", 9*time.Hour, 5*time.Hour, func(r *client.Run) { r.Location = "/acme/grouse/slack/grouse" }),
		newRun("a-client/02", "grouse", "statechart", "running", 5*time.Hour, 0, func(r *client.Run) { r.Location = "/acme/grouse/slack/grouse" }),
		newRun("a-client/03", "slack-listen", "statechart", "running", 5*time.Hour, 0, func(r *client.Run) { r.Parent, r.Jobs, r.Location = "a-client/02", 1, "/acme/grouse/slack/grouse" }),
		newRun("a-client/04", "conversation", "statechart", "running", 4*time.Hour, 0, func(r *client.Run) { r.Location, r.Key = "/acme/conversation", "slack:C1:U1:support" }),
		newRun("a-client/05", "turn", "flow", "running", 4*time.Hour, 0, func(r *client.Run) { r.Parent, r.Location = "a-client/04", "/acme/conversation" }),
		newRun("a-client/06", "slack-chat-ask", "statechart", "running", 3*time.Hour, 0, func(r *client.Run) { r.Parent, r.Timers, r.Location = "a-client/05", 1, "/acme/conversation" }),
		newRun("a-client/07", "slack-chat-ask", "statechart", "running", 2*time.Hour, 0, func(r *client.Run) { r.Parent, r.Timers, r.Location = "a-client/05", 1, "/acme/conversation" }),
		newRun("a-client/08", "people-find", "flow", "done", 4*time.Hour, 4*time.Hour, func(r *client.Run) { r.Parent, r.Location = "a-client/05", "/acme/conversation" }),
		newRun("a-client/09", "conversation", "statechart", "running", 3*time.Hour, 0, func(r *client.Run) { r.Location, r.Key, r.Timers = "/acme/conversation", "slack:C1:U2:support", 1 }),
		newRun("a-client/10", "conversation", "statechart", "running", time.Hour, 0, func(r *client.Run) { r.Location, r.Key, r.Timers = "/acme/conversation", "slack:C1:U3:support", 1 }),
		newRun("b-client/11", "door", "statechart", "waiting", 0, 0, func(r *client.Run) { r.Location = "/house/door" }),
		newRun("b-client/12", "digest", "flow", "failed", 20*time.Minute, 15*time.Minute, func(r *client.Run) { r.Failure, r.Location = "error", "/work/digest" }),
		newRun("b-client/13", "digest", "flow", "done", 30*time.Hour, 29*time.Hour, func(r *client.Run) { r.Location = "/work/digest" }),
		newRun("b-client/14", "fetch", "flow", "done", 19*time.Minute, 18*time.Minute, func(r *client.Run) { r.Parent, r.Location = "b-client/12", "/work/digest" }),
	}
	facts := map[string]fixed{
		"a-client/01": {Tree: "/acme", Lifetime: "singleton"},
		"a-client/02": {Tree: "/acme", Lifetime: "singleton"},
		"a-client/04": {Tree: "/acme", Lifetime: "keyed"},
	}
	v := listOf(runs, noSteps, facts, narrowedTo(t, url.Values{}), at, "a-client")
	for _, c := range []struct {
		s    section
		want string
	}{{v.Busy, "/house/door /acme/conversation#slack:C1:U1:support"}, {v.Idle, "/acme/conversation#slack:C1:U3:support /acme/conversation#slack:C1:U2:support"}, {v.Singletons, "/acme/grouse/slack/grouse"}, {v.Ended, "/work/digest /acme/grouse/slack/grouse"}} {
		if got := strings.Join(lineNames(c.s), " "); got != c.want {
			t.Errorf("%s holds %s, not %s", c.s.Name, got, c.want)
		}
	}
	busy := v.Busy.Lines[1]
	var chain []string
	for _, l := range busy.Chain {
		chain = append(chain, l.Machine)
	}
	if strings.Join(chain, " ") != "conversation turn slack-chat-ask" || busy.Chain[2].ID != "a-client/07" || busy.Waits != "timer" {
		t.Errorf("the chain to the deepest running run is %v, waiting on %q", busy.Chain, busy.Waits)
	}
	if got := v.Singletons.Lines[0].Waits; got != "job" {
		t.Errorf("a singleton's line waits on %q", got)
	}
	digest := v.Ended.Lines[0]
	if digest.Status != "failed" || digest.Failure != "error" || digest.Took != "5m 0s" || digest.Under != 1 {
		t.Errorf("an ended run is listed as %+v", digest)
	}
	if digest.When != page.When(at.Add(-15*time.Minute), at) {
		t.Errorf("an ended line gives the time %q, not when it ended", digest.When)
	}
	// An ended line gives how many runs are under it, which the page writes
	// only where there are any.
	if under := listParts(v).Ended; under.Lines[0].Under != 1 {
		t.Errorf("the ended lines are sent as %+v", under)
	}
	long := []*client.Run{newRun("a-client/1", "conversation", "statechart", "running", time.Hour, 0, nil)}
	for i, m := range []string{"turn", "support", "approval", "slack-chat-ask", "press"} {
		parent := long[i].ID
		long = append(long, newRun(fmt.Sprintf("a-client/%d", i+2), m, "flow", "running", time.Hour, 0, func(r *client.Run) { r.Parent = parent }))
	}
	l := listOf(long, noSteps, nil, narrowedTo(t, url.Values{}), at, "").Busy.Lines[0]
	if len(l.Front) != 1 || l.Between != "conversation › turn › support › approval › slack-chat-ask › press" || len(l.Back) != 1 || l.Back[0].Machine != "press" {
		t.Errorf("a chain of six is shown as %v, %q and %v", l.Front, l.Between, l.Back)
	}
	if got := v.Idle.Lines[0].Waits; got != "timer" {
		t.Errorf("an idle keyed run waits on %q", got)
	}
}

func Test_ui_runs_locations_are_listed_by_tree(t *testing.T) {
	runs := []*client.Run{
		newRun("lab-client/1", "boiler", "statechart", "running", time.Hour, 0, func(r *client.Run) { r.Location, r.Timers = "/home/devices/boiler", 1 }),
		newRun("lab-client/2", "thermostat", "statechart", "running", time.Hour, 0, func(r *client.Run) { r.Location, r.Key = "/home/rooms/thermostat", "kitchen" }),
		newRun("lab-client/3", "thermostat", "statechart", "running", time.Hour, 0, func(r *client.Run) { r.Location, r.Key = "/home/rooms/thermostat", "hall" }),
		newRun("lab-client/4", "away", "flow", "done", time.Hour, time.Minute, func(r *client.Run) { r.Location = "/home/scenes/away" }),
		newRun("lab-client/5", "step", "flow", "running", time.Hour, 0, func(r *client.Run) { r.Parent, r.Location = "lab-client/1", "/home/devices/boiler" }),
		newRun("ci-client/6", "digest", "flow", "running", time.Hour, 0, func(r *client.Run) { r.Location, r.Key, r.Jobs = "/work/digest", "daily", 1 }),
		newRun("ci-client/7", "prices", "flow", "running", time.Hour, 0, func(r *client.Run) { r.Location, r.Jobs = "/work/prices", 1 }),
	}
	facts := map[string]fixed{
		"lab-client/1": {Tree: "/home", Lifetime: "singleton"},
		"lab-client/2": {Tree: "/home", Lifetime: "keyed"},
		"lab-client/3": {Tree: "/home", Lifetime: "keyed"},
		"lab-client/4": {Tree: "/home", Lifetime: "transient"},
		"lab-client/5": {Tree: "/home"},
	}
	v := listOf(runs, noSteps, facts, narrowedTo(t, url.Values{}), at, "lab-client")
	var got []string
	for _, c := range v.Clients {
		for _, tr := range c.Trees {
			for _, p := range tr.Places {
				got = append(got, fmt.Sprintf("%s %s %s %s %s%s", c.Name, tr.Prefix, p.Name, p.Lifetime, p.Status, p.Says))
			}
		}
	}
	want := []string{
		"ci-client  /work/digest keyed 1 running",
		"ci-client  /work/prices  1 running",
		"lab-client /home devices/boiler singleton running",
		"lab-client /home rooms/thermostat keyed 2 running",
		"lab-client /home scenes/away transient ",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("Locations lists\n%s\nnot\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !v.Every.Current || v.Clients[1].Trees[0].Href != "/runs?at=%2Fhome" || v.Clients[1].Trees[0].Places[1].Href != "/runs?at=%2Fhome%2Frooms%2Fthermostat" {
		t.Errorf("the trees and locations narrow the page as %+v", v.Clients[1].Trees[0])
	}

	// The page draws Locations beside the sections.
	lc, viewer, _ := local(t)
	body := get(t, New(Config{List: &listed{from: viewer}, Lister: viewer, Client: lc.Client, Interval: time.Second, Shell: page.Shell{}}), "/runs")
	locations := partOf[struct{ Clients []clientPlaces }](t, partsOf(t, body), "locations")
	if len(locations.Clients) != 1 || len(locations.Clients[0].Trees) != 1 || !regexp.MustCompile(`^/runs\?at=%2Freview-[0-9a-f]+$`).MatchString(locations.Clients[0].Trees[0].Href) {
		t.Errorf("the page does not list the review's tree in Locations: %+v", locations)
	}
}

func Test_ui_runs_line_unfolds_to_the_runs_its_root_started(t *testing.T) {
	runs := []*client.Run{newRun("a-client/00", "conversation", "statechart", "running", 9*time.Hour, 0, func(r *client.Run) { r.Location, r.Key, r.Timers = "/acme/conversation", "slack:C1:U1:support", 1 })}
	// Thirty turns, one each quarter of an hour: the oldest six ended before
	// the window, and the newest runs.
	for i := range 30 {
		id := fmt.Sprintf("a-client/%02d", i+1)
		ago := time.Duration(30-i) * 15 * time.Minute
		ended := ago - time.Minute
		if i == 29 {
			ended = 0
		}
		status := map[bool]string{true: "running", false: "done"}[ended == 0]
		runs = append(runs, newRun(id, "turn", "flow", status, ago, ended, func(r *client.Run) { r.Parent = "a-client/00" }))
	}
	runs = append(runs,
		newRun("a-client/40", "answer", "flow", "running", 5*time.Minute, 0, func(r *client.Run) { r.Parent = "a-client/30" }),
		newRun("a-client/41", "slack-chat-ask", "statechart", "running", 4*time.Minute, 0, func(r *client.Run) { r.Parent, r.Tickets = "a-client/40", []string{"verdict"} }),
		newRun("a-client/42", "answer", "flow", "done", 25*time.Minute, 24*time.Minute, func(r *client.Run) { r.Parent = "a-client/28" }),
		newRun("a-client/43", "support", "agent", "done", 24*time.Minute, 23*time.Minute, func(r *client.Run) { r.Parent = "a-client/42" }),
	)
	steps := map[string]*client.State{
		"a-client/28": {Events: []run.Arrived{{Event: machine.Event{Name: "done", From: "answer"}}}},
		"a-client/27": {Error: "the model refused"},
	}
	l := listOf(runs, func(r *client.Run) *client.State { return steps[r.ID] }, nil, narrowedTo(t, url.Values{}), at, "a-client").Busy.Lines[0]
	if len(l.Rows) != 21 || !l.Rows[0].Own || l.Rows[0].Says != "child turn, timer" || l.More != 4 {
		t.Fatalf("the line unfolds to %d rows, the first %+v, with %d more", len(l.Rows), l.Rows[0], l.More)
	}
	var ids []string
	for _, r := range l.Rows[1:] {
		ids = append(ids, r.ID[len("a-client/"):])
	}
	if got := strings.Join(ids, " "); got != "30 29 28 27 26 25 24 23 22 21 20 19 18 17 16 15 14 13 12 11" {
		t.Errorf("the rows are %s, not the newest twenty", got)
	}
	if failed := l.Rows[4]; failed.Under != 0 || l.Rows[0].Under != 0 {
		t.Errorf("a row gives runs under it where there are none: %+v", failed)
	}
	newest, answered, failed := l.Rows[1], l.Rows[3], l.Rows[4]
	if newest.Name != "turn" || len(newest.Front) != 3 || newest.Front[2].Machine != "slack-chat-ask" || newest.Says != "ticket verdict" || newest.Under != 2 || newest.Took != "" {
		t.Errorf("a running turn is the row %+v", newest)
	}
	if len(answered.Front) != 3 || answered.Front[2].Machine != "support" || answered.Says != "done from answer" || answered.Under != 2 || answered.Took != "1m 0s" || answered.When != page.When(at.Add(-45*time.Minute), at) {
		t.Errorf("an ended turn is the row %+v", answered)
	}
	if failed.Says != "the model refused" {
		t.Errorf("a failed turn ended with %q", failed.Says)
	}

	// On the page, the line's button unfolds it: see list_test.js.
}

func Test_ui_runs_own_runs_wait_by_name(t *testing.T) {
	l, viewer, _ := local(t)
	h := New(Config{List: &listed{from: viewer}, Lister: viewer, Client: l.Client, Interval: time.Second, Shell: page.Shell{}})
	busy := partOf[section](t, partsOf(t, get(t, h, "/runs")), "busy")
	if len(busy.Lines) != 1 || busy.Lines[0].Machine != "review" || busy.Lines[0].Shown != "waiting" || !strings.HasPrefix(busy.Lines[0].Waits, "ticket verdict, timer too_long due ") {
		t.Errorf("the line of the client's own run is %+v", busy.Lines)
	}
}

func Test_ui_runs_narrowing_holds_for_the_whole_page(t *testing.T) {
	data := map[string]string{"team": "data"}
	runs := []*client.Run{
		newRun("ci-client/1", "digest", "flow", "running", time.Hour, 0, func(r *client.Run) { r.Location, r.Labels, r.Jobs = "/work/digest", data, 3 }),
		newRun("ci-client/2", "digest", "flow", "done", 2*time.Hour, time.Hour, func(r *client.Run) { r.Location, r.Labels = "/work/digest", data }),
		newRun("ci-client/3", "prices", "flow", "running", time.Hour, 0, func(r *client.Run) { r.Location, r.Jobs = "/work/prices", 1 }),
		newRun("ci-client/5", "other", "flow", "running", time.Hour, 0, func(r *client.Run) { r.Location, r.Labels, r.Jobs = "/workshop/x", data, 1 }),
		newRun("laptop-client/4", "review", "statechart", "running", time.Hour, 0, func(r *client.Run) { r.Location, r.Labels, r.Tickets = "/home/review", data, []string{"verdict"} }),
	}
	v := listOf(runs, noSteps, nil, narrowedTo(t, url.Values{"at": {"/work"}, "label": {"team=data"}}), at, "")
	if got := lineNames(v.Busy); len(got) != 1 || v.Busy.Lines[0].ID != "ci-client/1" || got[0] != "digest" || len(v.Ended.Lines) != 1 || len(v.Idle.Lines) != 0 {
		t.Errorf("the page holds %v and %v", got, lineNames(v.Ended))
	}
	if v.Every.Current || v.Every.Href != "/runs?label=team%3Ddata" {
		t.Errorf("every location is offered as %+v", v.Every)
	}
	v = listOf(runs, noSteps, nil, narrowedTo(t, url.Values{"label": {"team"}, "window": {"1h"}}), at, "")
	if got := strings.Join(lineNames(v.Busy), " "); got != "/home/review /workshop/x /work/digest" || len(v.Ended.Lines) != 1 {
		t.Errorf("narrowed to team in the last hour, the page holds %s and %v", got, lineNames(v.Ended))
	}
	// team= keeps only the empty value, and a name given twice is refused.
	v = listOf(runs, noSteps, nil, narrowedTo(t, url.Values{"label": {"team="}}), at, "")
	if len(v.Busy.Lines)+len(v.Ended.Lines) != 0 {
		t.Errorf("narrowed to team=, the page holds %v and %v", lineNames(v.Busy), lineNames(v.Ended))
	}
	if _, err := narrowingOf(url.Values{"label": {"team=data team"}}); err == nil || !strings.Contains(err.Error(), `"team" is given twice`) {
		t.Errorf("a narrowing to team twice gave %v", err)
	}
}

func Test_ui_runs_keyed_runs_are_listed_by_key(t *testing.T) {
	runs := []*client.Run{
		newRun("lab-client/1", "thermostat", "statechart", "running", 2*time.Hour, 0, func(r *client.Run) { r.Location, r.Key, r.Timers = "/home/rooms/thermostat", "kitchen", 1 }),
		newRun("lab-client/2", "thermostat", "statechart", "running", time.Hour, 0, func(r *client.Run) {
			r.Location, r.Key, r.Timers, r.Title = "/home/rooms/thermostat", "hall", 1, "a thermostat"
		}),
		newRun("lab-client/3", "away", "flow", "running", time.Hour, 0, func(r *client.Run) { r.Location, r.Jobs = "/home/scenes/away", 1 }),
	}
	facts := map[string]fixed{"lab-client/1": {Tree: "/home", Lifetime: "keyed"}, "lab-client/2": {Tree: "/home", Lifetime: "keyed"}, "lab-client/3": {Tree: "/home", Lifetime: "transient"}}
	v := listOf(runs, noSteps, facts, narrowedTo(t, url.Values{"at": {"/home/rooms/thermostat"}}), at, "lab-client")
	if got := strings.Join(lineNames(v.Idle), " "); got != "a thermostat#hall thermostat#kitchen" || len(v.Busy.Lines) != 0 {
		t.Errorf("the keyed runs are listed as %s", got)
	}
	if h := v.Here; h == nil || h.Location != "/home/rooms/thermostat" || h.Lifetime != "keyed" || h.Tree != "/home" || !h.Send || h.Start || h.Cancel == nil || h.Cancel.String() != "corbie run cancel /home/rooms/thermostat" {
		t.Errorf("the location's head is %+v", v.Here)
	}
	v = listOf(runs, noSteps, facts, narrowedTo(t, url.Values{"at": {"/home"}}), at, "lab-client")
	if got := strings.Join(lineNames(v.Idle), " "); got != "a thermostat#hall rooms/thermostat#kitchen" || v.Here != nil || lineNames(v.Busy)[0] != "scenes/away" {
		t.Errorf("at /home the runs are named %s and %v, with the head %+v", got, lineNames(v.Busy), v.Here)
	}
	if h := listOf(runs, noSteps, facts, narrowedTo(t, url.Values{"at": {"/home/scenes/away"}}), at, "lab-client").Here; h == nil || h.Send || !h.Start {
		t.Errorf("a transient location's head is %+v", h)
	}
	if h := listOf(runs, noSteps, nil, narrowedTo(t, url.Values{"at": {"/home/rooms/thermostat"}}), at, "ci-client").Here; h == nil || h.Cancel != nil || !h.Send || h.Start {
		t.Errorf("another client's keyed location has the head %+v", h)
	}
}

func Test_ui_runs_location_actions_run_their_commands(t *testing.T) {
	var calls []string
	command := func(_ context.Context, c page.Call) page.Answer {
		if found, _ := cli.Find(cli.Commands, c.Words); found == nil || found.Name != strings.Join(c.Words, " ") {
			t.Errorf("%q is not one of Corbie's commands", strings.Join(c.Words, " "))
		}
		calls = append(calls, c.String())
		if c.Words[1] == "cancel" && c.Args[0] == "/home/rooms/stuck" {
			return page.Answer{Status: 1, Out: `[{"taken":true,"id":"lab-client/5"},{"taken":false,"refused":"lab-client/6 has ended","id":"lab-client/6"}]`}
		}
		if c.Words[1] == "cancel" && c.Args[0] == "/home/rooms/empty" {
			return page.Answer{Out: `[]`, Said: "no run of this client's is running at /home/rooms/empty\n"}
		}
		if c.Words[1] == "cancel" {
			return page.Answer{Out: `[{"taken":true,"id":"lab-client/1"},{"taken":true,"id":"lab-client/2"}]`}
		}
		if c.Words[1] == "start" && c.Args[0] == "/home/scenes/locked" {
			return page.Answer{Status: 1, Out: `{"taken":false,"refused":"send:/home/scenes/locked was refused","denied":{"status":"denied","error":"send:/home/scenes/locked was refused","refused":"send:/home/scenes/locked","layer":"the ceiling of the client \"lab-client\"","fix":"corbie controller enrol lab-client --allow send:/home/scenes/locked"},"id":"lab-client/7"}`}
		}
		if c.Words[1] == "start" && c.Args[0] == "/home/scenes/marked" {
			return page.Answer{Status: 1, Out: `{"taken":false,"refused":"the definition failed its check","problems":[{"place":"stages.a","text":"a job needs approval"},{"place":"stages.b","text":"a job needs approval"}],"id":"lab-client/8"}`}
		}
		if c.Words[1] == "start" {
			return page.Answer{Out: `{"taken":true,"id":"lab-client/4"}`}
		}
		if strings.HasSuffix(c.Args[0], "#full") {
			return page.Answer{Status: 1, Out: `{"taken":false,"refused":"/home/rooms/thermostat is at its limit of 3 runs"}`}
		}
		return page.Answer{Out: `{"taken":true,"run":"lab-client/3"}`}
	}
	mine, err := identity.New("lab-client", identity.Client)
	if err != nil {
		t.Fatal(err)
	}
	list := &listed{from: client.New(nil, identity.Card{}, store.NewMemory().As(store.Party{Kind: store.Viewer}))}
	h := New(Config{List: list, Client: client.New(mine, identity.Card{}, nil), Command: command, Shell: page.Shell{}})
	post := func(act string, form url.Values) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/runs/at/"+act, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		h.ServeHTTP(w, r)
		return w
	}
	if w := post("cancel", url.Values{"at": {"/home/rooms/thermostat"}}); w.Code != 200 || w.Body.String() != "lab-client/1  taken; lab-client/2  taken" {
		t.Errorf("Cancel every run here answered %d %q", w.Code, w.Body.String())
	}
	if w := post("send", url.Values{"at": {"/home/rooms/thermostat"}, "key": {"hall"}, "event": {"set"}, "data": {` { "target" : 20 } `}}); w.Code != 200 || w.Body.String() != "taken by lab-client/3" {
		t.Errorf("Send answered %d %q", w.Code, w.Body.String())
	}
	if w := post("start", url.Values{"at": {"/home/scenes/away"}, "input": {`{"days": 2}`}}); w.Code != 200 || w.Body.String() != "started lab-client/4" {
		t.Errorf("Start answered %d %q", w.Code, w.Body.String())
	}
	// A send the controller refused fails the command, and the page gives
	// the reason in words.
	if w := post("send", url.Values{"at": {"/home/rooms/thermostat"}, "key": {"full"}, "event": {"set"}}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "refused: /home/rooms/thermostat is at its limit of 3 runs") || strings.Contains(w.Body.String(), "{") {
		t.Errorf("a refused Send answered %d %q", w.Code, w.Body.String())
	}
	// A start a permission refused gives the layer and the fix.
	if w := post("start", url.Values{"at": {"/home/scenes/locked"}}); w.Code != http.StatusConflict || w.Body.String() != "refused: send:/home/scenes/locked\n  by: the ceiling of the client \"lab-client\"\n  fix: corbie controller enrol lab-client --allow send:/home/scenes/locked\n" {
		t.Errorf("a refused Start answered %d %q", w.Code, w.Body.String())
	}
	// A start whose definition failed its check gives the problems.
	if w := post("start", url.Values{"at": {"/home/scenes/marked"}}); w.Code != http.StatusConflict || w.Body.String() != "refused: the definition failed its check\n  stages.a: a job needs approval\n  stages.b: a job needs approval\n" {
		t.Errorf("a Start refused for its problems answered %d %q", w.Code, w.Body.String())
	}
	// A cancel at a location with a run it could not cancel gives each run's
	// line.
	if w := post("cancel", url.Values{"at": {"/home/rooms/stuck"}}); w.Code != http.StatusConflict || w.Body.String() != "lab-client/5  taken; lab-client/6  refused: lab-client/6 has ended\n" {
		t.Errorf("a refused Cancel every run here answered %d %q", w.Code, w.Body.String())
	}
	// A cancel at a location where no run is running cancels none.
	if w := post("cancel", url.Values{"at": {"/home/rooms/empty"}}); w.Code != 200 || w.Body.String() != "no run of this client's is running at /home/rooms/empty" {
		t.Errorf("Cancel every run here, with none running, answered %d %q", w.Code, w.Body.String())
	}
	want := []string{
		"corbie run cancel /home/rooms/thermostat",
		`corbie run send /home/rooms/thermostat#hall set {"target":20}`,
		`corbie run start /home/scenes/away --input={"days":2}`,
		"corbie run send /home/rooms/thermostat#full set",
		"corbie run start /home/scenes/locked",
		"corbie run start /home/scenes/marked",
		"corbie run cancel /home/rooms/stuck",
		"corbie run cancel /home/rooms/empty",
	}
	if strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("the actions ran\n%s", strings.Join(calls, "\n"))
	}
	calls = nil
	if w := post("cancel", url.Values{"at": {"home"}}); w.Code != http.StatusBadRequest || len(calls) != 0 {
		t.Errorf("a cancel of no location answered %d and ran %v", w.Code, calls)
	}
	if w := post("start", url.Values{"at": {"/home/x"}, "input": {"not json"}}); w.Code != http.StatusBadRequest || len(calls) != 0 {
		t.Errorf("an input that is not JSON answered %d and ran %v", w.Code, calls)
	}
	h = New(Config{List: list, Command: command, Shell: page.Shell{}})
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/runs/at/cancel", strings.NewReader("at=%2Fhome"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if h.ServeHTTP(w, r); w.Code != http.StatusForbidden || len(calls) != 0 {
		t.Errorf("with no client, a cancel answered %d and ran %v", w.Code, calls)
	}
}

// listed is a list that holds the runs of a store at the moment it is
// asked.
type listed struct {
	from    *client.Client
	changed chan struct{}
}

func (f *listed) Runs() ([]*client.Run, error) {
	return f.from.List(context.Background(), client.Filter{Finished: true})
}
func (f *listed) Changed() <-chan struct{} { return f.changed }

const review = `statechart: review
initial: drafting
states:
  drafting:
    job: ./write.js
    on: { done: waiting }
  waiting:
    ticket: verdict
    timers: { too_long: 48h }
    on:
      verdict:
        - { go: approved, when: "${event.data.ok}" }
        - { go: drafting }
      too_long: gave_up
  approved: { end: done }
  gave_up: { end: failed }
`

// local runs a store in memory, with a controller and a runner, and starts
// the review on it, which waits on its ticket once its job is done.
func local(t *testing.T) (*client.Local, *client.Client, string) {
	t.Helper()
	ctx := context.Background()
	l, err := client.NewLocal(ctx, permission.Layer{Allow: []string{"all"}}, func(string, error) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)
	l.Controller.AnyRunner = true
	draft, err := machine.Parse([]byte(review), machine.Given(map[string]string{"write.js": "return 'a draft'"}))
	if err != nil {
		t.Fatal(err)
	}
	id, err := l.Run(ctx, draft, client.Start{})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); ; {
		r, err := l.Show(ctx, id)
		if err == nil && len(r.Tickets) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the review never waited on its ticket: %+v %v", r, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	viewer := client.New(nil, l.Client.Controller, l.Memory.As(store.Party{Kind: store.Viewer, Controller: l.Client.Controller.Name}))
	return l, viewer, id
}

func get(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s answered %d: %s", path, w.Code, w.Body.String())
	}
	return w.Body.String()
}

func Test_ui_runs_own_run_shown_in_full(t *testing.T) {
	// The job of a hook a step starts is marked by the hook's name, and a
	// job's failure that ended the run is noted.
	restart := &machine.Job{Name: "restart", Tool: map[string]any{"toolkit": "infra"}}
	hook := &machine.Job{Name: "restart.approval", Hook: "approval"}
	entries := []client.Entry{{ID: "a-client/1", Step: 1,
		Events: []run.Arrived{{Event: machine.Event{Name: "failed", From: "turn#1"}}},
		Asks: []run.Ask{
			{Kind: run.AskHold, Name: "restart#1", Job: restart},
			{Kind: run.AskHold, Name: "look#1", Job: &machine.Job{Name: "look"}},
			{Kind: run.AskChild, Name: "restart.approval#1", Child: "a-client/2", Job: hook},
		}}}
	byID := map[string]*client.Run{
		"a-client/2": {ID: "a-client/2", Machine: "approval", Type: "flow"},
	}
	st := &client.State{Jobs: []client.Job{
		{Name: restart.Name, Held: true},
		{Name: hook.Name, Hook: hook.Hook},
	}}
	m := marksOf("a-client/1", entries, "failed", st, byID)
	if m.Children[drawing.HookJob("approval")].ID != "a-client/2" {
		t.Errorf("the hook's run is known as %+v", m.Children)
	}
	if strings.Join(m.Going, ", ") != "restart, hook approval" || strings.Join(m.Steps[0].Failed, " ") != "turn" || !m.Failed {
		t.Errorf("the run is marked as %+v", m)
	}

	// A tool's job names the toolkit it is from, as Corbie shows it.
	var held *stepRow
	for _, r := range rowsOf("a-client/1", entries, byID, nil, at, at) {
		if r.Kind == "held" && strings.Contains(r.Said(), "restart") {
			held = &r
		}
	}
	if held == nil || !slices.Contains(held.Facts, fact{Name: "toolkit", Text: "infra"}) {
		t.Errorf("the held tool does not name its toolkit: %+v", held)
	}

	// A hook's result is a row of the hook, on the hook's card, and the
	// result of the tool it ran for is the one the model was given.
	ended := append(slices.Clone(entries),
		client.Entry{ID: "a-client/1", Step: 2,
			Events: []run.Arrived{{Event: machine.Event{Name: "done", From: "restart.approval", Data: map[string]any{"ok": true}}, Own: true}}},
		client.Entry{ID: "a-client/1", Step: 3,
			Events: []run.Arrived{
				{Event: machine.Event{Name: "done", From: "restart", Data: "restarted"}},
				{Event: machine.Event{Name: "failed", From: "restart.approval@2"}, Own: true},
			}})
	helper := map[string]*client.Run{"a-client/1": {ID: "a-client/1", Machine: "helper", Type: "agent"}, "a-client/2": byID["a-client/2"]}
	var hookRows, cards []string
	for _, r := range rowsOf("a-client/1", ended, helper, nil, at, at) {
		hookRows, cards = append(hookRows, r.Said()), append(cards, strings.Join(r.Cards, " "))
		if r.Said() == "hook approval started approval" && fmt.Sprint(r.Out) != "map[ok:true]" {
			t.Errorf("the hook's row gives the result %v", r.Out)
		}
	}
	if i := slices.Index(hookRows, "hook approval done"); i < 0 || cards[i] != drawing.HookJob("approval") || !slices.Contains(hookRows, "hook approval failed") {
		t.Errorf("the hook's rows are %q on the cards %q", hookRows, cards)
	}
	if n := len(slices.DeleteFunc(slices.Clone(hookRows), func(r string) bool { return r != "restart done" })); n != 1 || slices.Contains(hookRows, "restart failed") {
		t.Errorf("a hook's result is shown as its job's: %q", hookRows)
	}
	if got := marksOf("a-client/1", ended, "running", nil, byID).Steps[2].Failed; strings.Join(got, ", ") != "hook approval" {
		t.Errorf("a failed hook marks %q", got)
	}

	// A flow's and a statechart's hook is no stage or state: its row says the
	// hook started its run.
	for _, kind := range []string{"flow", "statechart"} {
		asked := []client.Entry{{ID: "a-client/4", Step: 1,
			Asks: []run.Ask{
				{Kind: run.AskHold, Name: "ship#1", Job: &machine.Job{Name: "ship", Approve: true}},
				{Kind: run.AskChild, Name: "ship.approval#1", Child: "a-client/5", Job: &machine.Job{Name: "ship.approval", Hook: "approval"}},
			}}}
		of := map[string]*client.Run{
			"a-client/4": {ID: "a-client/4", Machine: "deploy", Type: kind},
			"a-client/5": {ID: "a-client/5", Machine: "approval", Type: "flow", Parent: "a-client/4"},
		}
		var said []string
		for _, r := range rowsOf("a-client/4", asked, of, nil, at, at) {
			said = append(said, r.Said())
		}
		if !slices.Contains(said, "held ship for approval") || !slices.Contains(said, "hook approval started approval") {
			t.Errorf("a %s's hook is shown as %q", kind, said)
		}
	}

	// A child's rows are under the row that started it, and an ended child
	// is folded.
	now := at
	tree := []client.Entry{
		{ID: "a-client/1", Step: 1, Time: now, Shown: machine.Shown{States: []string{"answering"}},
			Events: []run.Arrived{{Event: machine.Event{Name: "start"}}},
			Asks:   []run.Ask{{Kind: run.AskChild, Name: "answering", Child: "a-client/2"}}},
		{ID: "a-client/2", Step: 1, Time: now, Shown: machine.Shown{Stages: map[string]string{"asker": "running"}}},
		{ID: "a-client/2", Step: 2, Time: now, Status: "done", Shown: machine.Shown{Stages: map[string]string{"asker": "done"}},
			Events: []run.Arrived{{Event: machine.Event{Name: "done", From: "asker"}}}},
	}
	byID = map[string]*client.Run{
		"a-client/1": {ID: "a-client/1", Machine: "conversation", Type: "statechart", Status: "running"},
		"a-client/2": {ID: "a-client/2", Machine: "turn", Type: "flow", Status: "done", Parent: "a-client/1", Started: now, Ended: now.Add(time.Second)},
	}
	rows := rowsOf("a-client/1", tree, byID, nil, now, now)
	var said []string
	for _, r := range rows {
		said = append(said, r.Said())
	}
	if strings.Join(said, "; ") != "started; entered answering; state answering started turn" {
		t.Fatalf("the run's rows are %q", said)
	}
	g := rows[2].Group
	if g == nil || !g.Ended || g.Steps != 2 || len(g.Rows) != 2 || g.Rows[0].Said() != "stage asker done" || g.Rows[0].Depth != 1 || g.Rows[1].Said() != "done" {
		t.Errorf("the child's rows are not under the row that started it: %+v", g)
	}

	// An agent's turn is the job named turn, whatever script makes it, and
	// its number is the turn the step shows the agent on.
	turn := func(name string) run.Ask {
		return run.Ask{Kind: run.AskScript, Name: name, Job: &machine.Job{Script: "./model.js", Input: map[string]any{"model": map[string]any{"name": "test-model"}}}}
	}
	agent := []client.Entry{
		{ID: "a-client/1", Step: 1, Time: now, Shown: machine.Shown{Turn: 1}, Asks: []run.Ask{turn("turn")}},
		{ID: "a-client/1", Step: 2, Time: now, Shown: machine.Shown{Turn: 1},
			Events: []run.Arrived{{Event: machine.Event{Name: "done", From: "turn", Data: map[string]any{"calls": []any{map[string]any{"name": "add", "args": map[string]any{"n": 41}}}, "stop": "tools"}}}},
			Asks:   []run.Ask{{Kind: run.AskScript, Name: "add", Job: &machine.Job{Script: "./add.js"}}}},
		{ID: "a-client/1", Step: 3, Time: now, Shown: machine.Shown{Turn: 2},
			Events: []run.Arrived{{Event: machine.Event{Name: "done", From: "add", Data: 42}}}, Asks: []run.Ask{turn("turn#2")}},
		{ID: "a-client/1", Step: 4, Time: now, Status: "done", Shown: machine.Shown{Turn: 2},
			Events: []run.Arrived{{Event: machine.Event{Name: "done", From: "turn#2", Data: map[string]any{"text": "It is 42.", "stop": "end"}}}}},
	}
	said = nil
	for _, r := range rowsOf("a-client/1", agent, map[string]*client.Run{"a-client/1": {ID: "a-client/1", Machine: "adder", Type: "agent", Status: "done"}}, nil, now, now) {
		said = append(said, r.Said())
	}
	if got := strings.Join(said, "; "); got != "started; turn 1 to test-model; turn 1 called add(n: 41); add done; turn 2 to test-model; turn 2 replied It is 42.; done" {
		t.Errorf("the agent's rows are %q", got)
	}
	if got := shownOf(&client.State{Shown: machine.Shown{Turn: 2}}); got != "turn 2" {
		t.Errorf("an agent on its second turn is listed as [%s]", got)
	}

	l, viewer, id := local(t)
	h := New(Config{List: &listed{from: viewer}, Lister: viewer, Client: l.Client, Command: nil, Interval: time.Second, Shell: page.Shell{}})
	body := get(t, h, "/run/"+id)
	tickets, err := l.Tickets(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	parts := partsOf(t, body)
	waits := partOf[waitsPart](t, parts, "waits")
	if !slices.ContainsFunc(waits.Waits, func(w wait) bool { return w.Ticket == "verdict" && w.Value == tickets["verdict"] }) ||
		!slices.ContainsFunc(waits.Waits, func(w wait) bool { return strings.HasPrefix(w.Text, "timer too_long due ") }) || !waits.Send || waits.ID != id {
		t.Errorf("the run's own page waits on %+v", waits)
	}
	if slices.ContainsFunc(waits.Waits, func(w wait) bool { return strings.Contains(w.Text, "events at") }) {
		t.Errorf("the run's page lists events at a key as something it waits on")
	}
	steps := partOf[stepsPart](t, parts, "steps")
	for _, want := range [][2]string{{"entered drafting", "drafting"}, {"left drafting, entered waiting", "waiting"}} {
		if found, named := saying(steps.Rows, want[0], want[1]); !found || !named {
			t.Errorf("the run's own Steps do not say %s, with %s bold", want[0], want[1])
		}
	}
	s := partOf[shown](t, parts, "shown")
	if !slices.ContainsFunc(s.Lines, func(l line) bool {
		return l.Way == "in" && strings.HasPrefix(l.Text, "done from drafting") && l.Machine == "review"
	}) {
		t.Errorf("the record of the run's newest row is %+v", s.Lines)
	}
	if now, taken := marked(s.Drawing); len(now) == 0 || !taken {
		t.Errorf("the run's drawing has %v now, and a transition taken: %v", now, taken)
	}
}

func Test_ui_runs_a_step_shows_its_run_as_it_was(t *testing.T) {
	// The drawing of the first step has the run in drafting, and no
	// transition taken.
	l, viewer, id := local(t)
	h := New(Config{List: &listed{from: viewer}, Lister: viewer, Client: l.Client, Interval: time.Second, Shell: page.Shell{}})
	answer := get(t, h, "/run/"+id+"/at?row="+url.QueryEscape(id+"/1/0"))
	s := decoded[shown](t, []byte(answer))
	if now, taken := marked(s.Drawing); s.Row == nil || s.Row.Step != 1 || len(now) != 1 || now[0] != "drafting" || taken {
		t.Errorf("the run is not drawn as of its first step: %v, taken %v, at %+v", now, taken, s.Row)
	}
	if s.Row == nil || s.Row.Said() != "entered drafting" || !slices.ContainsFunc(s.Lines, func(l line) bool { return l.Way == "in" && l.Text == "start" }) || strings.Contains(answer, "done from drafting") {
		t.Errorf("the details are not those of the first step:\n%s", answer)
	}

	// A send names its address and links to the run that took it or that
	// it started, and its record says what `corbie run show --record` says;
	// one that went nowhere says why. An event a run sent links to that
	// run, a call links to the run it started, and the path begins with the
	// run whose send started the root.
	sent := at.Add(-time.Hour)
	key := "slack:C1:U1:support"
	byID := map[string]*client.Run{
		"a-client/1": {ID: "a-client/1", Machine: "slack-listen", Type: "statechart", Status: "running", Location: "/acme/grouse/slack/grouse"},
		"a-client/2": {ID: "a-client/2", Machine: "slack-chat-ask", Type: "statechart", Status: "done", Location: "/acme/grouse/slack/chat/ask"},
		"a-client/3": {ID: "a-client/3", Machine: "boiler", Type: "statechart", Status: "running", Location: "/home/devices/boiler"},
		"a-client/4": {ID: "a-client/4", Machine: "conversation", Type: "statechart", Status: "running", Cause: run.Cause{Run: "a-client/1", Step: 3}, Location: "/acme/conversation", Key: key},
		"a-client/5": {ID: "a-client/5", Machine: "turn", Type: "flow", Status: "running", Parent: "a-client/4", Location: "/acme/conversation"},
		"a-client/6": {ID: "a-client/6", Machine: "weather", Type: "flow", Status: "done", Location: "/home/weather"},
	}
	sends := client.Entry{ID: "a-client/1", Step: 3, Time: sent, Status: "running",
		Events: []run.Arrived{
			{Event: machine.Event{Name: "answer", Sender: &machine.Address{At: "/acme/conversation", Key: &key, Run: "a-client/4"}}},
			{Event: machine.Event{Name: "poke", Sender: &machine.Address{Client: "panel"}}},
		},
		Asks: []run.Ask{
			{Kind: run.AskEvent, Location: "/acme/conversation", Key: key, Run: "a-client/4", To: "a-client/4", Event: &machine.Event{Name: "message"}},
			{Kind: run.AskEvent, Location: "/home/devices/boiler", To: "a-client/3", Event: &machine.Event{Name: "set"}},
			{Kind: run.AskEvent, Location: "/acme/conversation", Key: "slack:C2:U1:support", Undelivered: true, Text: "the limit of 2 runs at /acme/conversation is reached", Event: &machine.Event{Name: "message"}},
			{Kind: run.AskCall, Name: "weather", Location: "/home/weather", Run: "a-client/6", Job: &machine.Job{Input: map[string]any{"days": 2}}},
			{Kind: run.AskEvent, Client: "panel", Undelivered: true, Text: "a client has no inbox", Event: &machine.Event{Name: "ack"}},
		}}
	rows := rowsOf("a-client/1", []client.Entry{sends}, byID, nil, at, sent)
	var said []string
	for _, r := range rows {
		said = append(said, r.Said())
	}
	if strings.Join(said, "\n") != strings.Join([]string{
		"⇠ answer from /acme/conversation#slack:C1:U1:support",
		"⇠ poke from client:panel",
		"⇢ sent message to /acme/conversation#slack:C1:U1:support · started conversation",
		"⇢ sent set to /home/devices/boiler · boiler",
		"⇢ sent message to /acme/conversation#slack:C2:U1:support · undelivered",
		"⇢ called /home/weather · weather",
		"⇢ sent ack to client:panel · undelivered",
	}, "\n") {
		t.Errorf("the sends are\n%s", strings.Join(said, "\n"))
	}
	linkIn := func(r stepRow) string {
		for _, w := range r.What {
			if w.Run != nil {
				return w.Run.ID
			}
		}
		return ""
	}
	if linkIn(rows[0]) != "a-client/4" || linkIn(rows[1]) != "" || linkIn(rows[2]) != "a-client/4" || linkIn(rows[3]) != "a-client/3" || linkIn(rows[5]) != "a-client/6" {
		t.Errorf("the sends link to %q %q %q %q %q", linkIn(rows[0]), linkIn(rows[1]), linkIn(rows[2]), linkIn(rows[3]), linkIn(rows[5]))
	}
	if rows[4].Facts[len(rows[4].Facts)-1].Text != "the limit of 2 runs at /acme/conversation is reached" || rows[5].In == nil || rows[2].Kind != "send" || rows[4].Kind != "send undelivered" || rows[0].Kind != "got" {
		t.Errorf("an undelivered send says %+v as %q, and a call was given %v", rows[4].Facts, rows[4].Kind, rows[5].In)
	}
	said = nil
	for _, l := range lines(sends, "slack-listen", sent) {
		said = append(said, l.Text)
	}
	if strings.Join(said, "\n") != strings.Join([]string{
		"answer from /acme/conversation#slack:C1:U1:support a-client/4",
		"poke from client:panel",
		"send message to /acme/conversation#slack:C1:U1:support · started a-client/4",
		"send set to /home/devices/boiler · a-client/3",
		"send message to /acme/conversation#slack:C2:U1:support · undelivered: the limit of 2 runs at /acme/conversation is reached",
		"job weather: a call to /home/weather, a-client/6",
		"send ack to client:panel · undelivered: a client has no inbox",
	}, "\n") {
		t.Errorf("the record of the sends says\n%s", strings.Join(said, "\n"))
	}
	if f := rows[6].Facts; rows[6].Kind != "send undelivered" || f[1].Name != "to" || f[1].Text != "client:panel" || f[len(f)-1].Text != "a client has no inbox" {
		t.Errorf("a reply to a client says %+v as %q", f, rows[6].Kind)
	}
	if rows[0].Time != sent.UTC().Format("15:04:05") {
		t.Errorf("a step's time is %q", rows[0].Time)
	}
	started := rowsOf("a-client/4", []client.Entry{{ID: "a-client/4", Step: 1, Time: sent, Status: "running"}}, byID, nil, at, sent)
	if len(started) != 1 || started[0].Said() != "started by /acme/grouse/slack/grouse" || linkIn(started[0]) != "a-client/1" {
		t.Errorf("a run a send started begins with %+v", started)
	}

	// The controller notes an event that was not delivered, or that went to
	// another run, in a message named for the send: the send's row says so,
	// and the note has no row of its own. A send to a keyed run by its ID
	// gives the run's key.
	notes := []client.Entry{{ID: "a-client/1", Step: 4, Time: sent, Status: "running", Asks: []run.Ask{
		{Kind: run.AskEvent, Location: "/home/devices/boiler", To: "a-client/3", Event: &machine.Event{Name: "off"}, Message: "a-client.1.00000004.0001.send"},
		{Kind: run.AskEvent, Location: "/acme/conversation", Key: key, To: "a-client/7", Event: &machine.Event{Name: "message"}, Message: "a-client.1.00000004.0002.send"},
		{Kind: run.AskEvent, Location: "/acme/conversation", To: "a-client/4", Direct: true, Event: &machine.Event{Name: "pong"}, Message: "a-client.1.00000004.0003.send"},
	}}}
	for i, n := range []struct{ message, text string }{
		{"a-client.1.00000004.0001.send.note", "the event off sent to /home/devices/boiler was not delivered: /home/devices/boiler does not receive off from the run a-client/1 at /acme/grouse/slack/grouse"},
		{"a-client.1.00000004.0002.send.moved.4", "the event message sent to /acme/conversation#slack:C1:U1:support went to the run a-client/4, not a-client/7"},
	} {
		notes = append(notes, client.Entry{ID: "a-client/1", Step: 5 + i, Time: sent, Status: "running",
			Events: []run.Arrived{{Event: machine.Event{Name: "note", Data: n.text}, Source: "ctl/inbox/ctl/" + n.message, Own: true}},
			Asks:   []run.Ask{{Kind: run.AskNote, Text: n.text}}})
	}
	rows = rowsOf("a-client/1", notes, byID, nil, at, sent)
	said = nil
	for _, r := range rows {
		said = append(said, r.Said())
	}
	if strings.Join(said, "\n") != strings.Join([]string{
		"⇢ sent off to /home/devices/boiler · undelivered",
		"⇢ sent message to /acme/conversation#slack:C1:U1:support · conversation",
		"⇢ sent pong to /acme/conversation#slack:C1:U1:support · conversation",
	}, "\n") {
		t.Errorf("the noted sends are\n%s", strings.Join(said, "\n"))
	}
	if len(rows) == 3 && (rows[0].Facts[len(rows[0].Facts)-1].Text != "/home/devices/boiler does not receive off from the run a-client/1 at /acme/grouse/slack/grouse" || linkIn(rows[1]) != "a-client/4" || linkIn(rows[0]) != "") {
		t.Errorf("an undelivered send says %+v, and a moved one links to %q", rows[0].Facts, linkIn(rows[1]))
	}

	// A job asked again has its own input and output: Corbie writes the
	// ask as answering#2, and the end as from answering.
	again := func(typ string, end string) []stepRow {
		job := func(name, child, input string) run.Ask {
			if typ == "agent" {
				return run.Ask{Kind: run.AskScript, Name: name, Job: &machine.Job{Script: "work.sh", Input: input}}
			}
			return run.Ask{Kind: run.AskChild, Name: name, Child: child, Job: &machine.Job{Machine: "work", Input: input}}
		}
		ended := func(data string) []run.Arrived {
			return []run.Arrived{{Event: machine.Event{Name: end, From: "answering", Data: data}}}
		}
		runs := map[string]*client.Run{"a-client/1": {ID: "a-client/1", Machine: "conversation", Type: typ, Status: "running"}}
		return rowsOf("a-client/1", []client.Entry{
			{ID: "a-client/1", Step: 1, Time: sent, Status: "running", Asks: []run.Ask{job("answering", "a-client/2", "first")}},
			{ID: "a-client/1", Step: 2, Time: sent, Status: "running", Events: ended("one"), Asks: []run.Ask{job("answering#2", "a-client/3", "second")}},
			{ID: "a-client/1", Step: 3, Time: sent, Status: "running", Events: ended("two")},
		}, runs, nil, at, sent)
	}
	if rows := again("statechart", "done"); len(rows) != 3 || rows[1].In != "first" || rows[1].Out != "one" || rows[2].In != "second" || rows[2].Out != "two" {
		t.Errorf("a job asked again is shown as %+v", rows)
	}
	if rows := again("agent", "failed"); len(rows) != 3 || rows[1].In != "first" || rows[2].In != "second" || rows[2].Facts[0].Text != "answering#2" {
		t.Errorf("an agent's job asked again is shown as %+v", rows)
	}

	// A step's details hold the values its run's jobs emitted since the
	// step before.
	record := []client.Entry{
		{ID: "a-client/1", Step: 1, Time: sent, Status: "running"},
		{ID: "a-client/1", Time: sent, Job: "hearing", Name: "early", Data: "no"},
		{ID: "a-client/1", Step: 2, Time: sent, Status: "running"},
		{ID: "a-client/1", Time: sent, Job: "hearing#2", Name: "answer", Data: "yes"},
		{ID: "a-client/2", Step: 1, Time: sent, Status: "running"},
		{ID: "a-client/1", Step: 3, Time: sent, Status: "running"},
		{ID: "a-client/1", Time: sent, Job: "hearing#2", Name: "late", Data: "no"},
	}
	cut, own := cutAt(record, &stepRow{Run: link{ID: "a-client/1"}, Step: 3})
	if len(cut) != 3 || len(own) != 2 || lines(own[0], "slack-listen", sent)[0].Text != "hearing#2 answer: yes" || own[1].Step != 3 {
		t.Errorf("step 3 is cut as %+v, and its details hold %+v", cut, own)
	}

	under := map[string][]*client.Run{"a-client/4": {byID["a-client/5"]}}
	var path []string
	for _, l := range pathOf(byID["a-client/5"], byID, under, map[string]fixed{"a-client/4": {}}) {
		path = append(path, fmt.Sprintf("%s %q", l.Machine, l.Sent))
	}
	if strings.Join(path, ", ") != `slack-listen "", conversation "a send", turn ""` {
		t.Errorf("the path is %v", path)
	}
	if got := pathOf(byID["a-client/4"], byID, under, nil)[1].Sent; got != "a send or a call" {
		t.Errorf("a root another client's tree holds was started by %q", got)
	}
}

func Test_ui_runs_other_clients_run_shows_no_record(t *testing.T) {
	_, viewer, id := local(t)
	other, err := identity.New("other-client", identity.Client)
	if err != nil {
		t.Fatal(err)
	}
	someone := client.New(other, viewer.Controller, viewer.Store)
	h := New(Config{List: &listed{from: viewer}, Lister: viewer, Client: someone, Interval: time.Second, Shell: page.Shell{}})
	parts := partsOf(t, get(t, h, "/run/"+id))
	if summary := partOf[map[string]any](t, parts, "summary"); summary["Status"] != "running" || summary["Cancel"] != nil {
		t.Errorf("another client's run does not show its status alone: %v", summary)
	}
	if _, ok := parts["steps"]; ok || partOf[map[string]any](t, parts, "page")["Mine"] != false {
		t.Errorf("another client's run shows its Steps")
	}
	if s, ok := parts["shown"]; ok {
		t.Errorf("another client's run shows its record: %s", s)
	}
	waits := partOf[waitsPart](t, parts, "waits")
	if slices.ContainsFunc(waits.Waits, func(w wait) bool { return w.Value != "" }) {
		t.Errorf("another client's run shows a ticket's value: %+v", waits.Waits)
	}
	if !waits.Send {
		t.Errorf("another client's running statechart is not offered Send, whose receipt says whether it is taken")
	}
	if !waits.Reply {
		t.Errorf("another client's running run does not take a ticket's value to answer it: %+v", waits)
	}
}

func Test_ui_runs_actions_run_their_commands(t *testing.T) {
	var calls []page.Call
	command := func(_ context.Context, c page.Call) page.Answer {
		if found, _ := cli.Find(cli.Commands, c.Words); found == nil || found.Name != strings.Join(c.Words, " ") {
			t.Errorf("%q is not one of Corbie's commands", strings.Join(c.Words, " "))
		}
		calls = append(calls, c)
		return page.Answer{Out: `{"taken":true}`}
	}
	mine, err := identity.New("lab-client", identity.Client)
	if err != nil {
		t.Fatal(err)
	}
	list := &listed{from: client.New(nil, identity.Card{}, store.NewMemory().As(store.Party{Kind: store.Viewer}))}
	h := New(Config{List: list, Client: client.New(mine, identity.Card{}, nil), Command: command, Shell: page.Shell{}})
	own, other := "lab-client/20261015T091204.118Z-3be1c07a2f", "ci-client/20261015T091204.118Z-3be1c07a2f"
	post := func(path string, form url.Values) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		h.ServeHTTP(w, r)
		return w
	}
	if w := post("/run/"+own+"/reply", url.Values{"ticket": {"e346df80"}, "value": {` { "ok" : true } `}}); w.Code != 200 || w.Body.String() != "taken" {
		t.Errorf("Reply answered %d %q", w.Code, w.Body.String())
	}
	post("/run/"+own+"/send", url.Values{"event": {"poke"}, "data": {"[1, 2]"}})
	post("/run/"+own+"/cancel", nil)
	post("/run/"+other+"/reply", url.Values{"ticket": {"77aa"}, "value": {"3"}})
	post("/run/"+other+"/send", url.Values{"event": {"poke"}})
	want := []string{
		"corbie run reply " + own + ` e346df80 {"ok":true}`,
		"corbie run send " + own + " poke [1,2]",
		"corbie run cancel " + own,
		"corbie run reply " + other + " 77aa 3",
		"corbie run send " + other + " poke",
	}
	if len(calls) != len(want) {
		t.Fatalf("the actions ran %v", calls)
	}
	for i, c := range calls {
		if c.String() != want[i] {
			t.Errorf("an action ran %q, not %q", c.String(), want[i])
		}
	}
	if w := post("/run/"+other+"/cancel", nil); w.Code != http.StatusForbidden {
		t.Errorf("Cancel on another client's run, with no controller, answered %d", w.Code)
	}
	if w := post("/run/"+own+"/reply", url.Values{"ticket": {"aa"}, "value": {"not json"}}); w.Code != http.StatusBadRequest {
		t.Errorf("an answer that is not JSON answered %d", w.Code)
	}
	for kind, offered := range map[string]bool{"statechart": true, "flow": false, "agent": false} {
		if sends(&client.Run{Type: kind, Status: "running"}) != offered {
			t.Errorf("Send on a running %s is offered: %v", kind, !offered)
		}
	}
	h = New(Config{List: list, Client: client.New(mine, identity.Card{}, nil), Controller: true, Command: command, Shell: page.Shell{}})
	calls = nil
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/run/"+other+"/cancel", nil))
	if len(calls) != 1 || calls[0].String() != "corbie controller cancel "+other {
		t.Errorf("with the controller, Cancel on another client's run ran %v", calls)
	}
}

func Test_ui_runs_result_file_is_a_download(t *testing.T) {
	w := httptest.NewRecorder()
	download(w, "pages[2]", strings.NewReader("<script>alert(1)</script>"))
	h := w.Header()
	if h.Get("Content-Type") != "application/octet-stream" || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Disposition") != `attachment; filename=pages-2` {
		t.Errorf("a result file is sent with %v", h)
	}
}

// counting is a store that counts its reads.
type counting struct {
	store.Store
	reads atomic.Int64
}

func (c *counting) Read(ctx context.Context, name string) ([]byte, store.Mark, error) {
	c.reads.Add(1)
	return c.Store.Read(ctx, name)
}

func Test_ui_runs_a_run_is_named_by_its_title(t *testing.T) {
	l, viewer, _ := local(t)
	ctx := context.Background()
	submit(t, l, "/house", map[string]string{"door.yaml": "statechart: door\nlifetime: keyed\ntitle: \"door for ${input.who}\"\ninitial: shut\nstates:\n  shut:\n    on: { open: opened }\n  opened: { end: done }\n"})
	key := "door:7"
	if _, err := l.Send(ctx, machine.Address{At: "/house/door", Key: &key}, "knock", map[string]any{"who": "zummed"}, 0); err != nil {
		t.Fatal(err)
	}
	id := waitFor(t, viewer, func(r *client.Run) bool { return r.Location == "/house/door" && r.Step > 0 })

	// The client that started the run lists it by its title followed by
	// its key, and heads its page by its title, with the key in the tooltip
	// and beside the title. A list drawn again reads nothing more.
	counted := &counting{Store: l.Client.Store}
	c := client.New(l.Client.ID, l.Client.Controller, counted)
	h := New(Config{List: &listed{from: viewer}, Lister: viewer, Client: c, Interval: time.Second, Shell: page.Shell{}})
	list := get(t, h, "/runs")
	if once := counted.reads.Load(); get(t, h, "/runs") != list || counted.reads.Load() != once {
		t.Errorf("the list drawn again read %d more times", counted.reads.Load()-once)
	}
	lineOf := func(list string) rootLine {
		t.Helper()
		parts := partsOf(t, list)
		for _, name := range []string{"busy", "idle", "singletons", "ended"} {
			for _, l := range partOf[section](t, parts, name).Lines {
				if l.ID == id {
					return l
				}
			}
		}
		t.Fatalf("no line lists %s:\n%s", id, list)
		return rootLine{}
	}
	if l := lineOf(list); l.Name != "door for zummed" || l.Key != "#door:7" || !l.Titled || l.Tip != "door for zummed\n/house/door#door:7\n"+id {
		t.Errorf("the run's line is not named by its title: %+v", l)
	}
	body := get(t, h, "/run/"+id)
	parts := partsOf(t, body)
	if s := partOf[summaryPart](t, parts, "summary"); s.Title != "door for zummed" || s.Address != "/house/door#door:7" || s.At != "/runs?at=%2Fhouse%2Fdoor" || s.Location != "/house/door" {
		t.Errorf("the run's page is headed %+v", s)
	}
	if !strings.Contains(body, "<title>door for zummed · Corbie</title>") {
		t.Errorf("the run's page is not titled by its title")
	}
	if rows := partOf[stepsPart](t, parts, "steps").Rows; len(rows) == 0 || rows[0].Run.Tip != "door for zummed\n/house/door#door:7\n"+id {
		t.Errorf("the run's rows name it as %+v", rows)
	}

	// Where the UI offers Machines, the run's page links to its machine,
	// asked for at its location.
	var asked []string
	machine := func(_ context.Context, location string, cards []string) (string, error) {
		asked = append(asked, fmt.Sprint(location, " ", cards))
		return "/machines?at=%2Fhouse%2Fdoor", nil
	}
	h = New(Config{List: &listed{from: viewer}, Lister: viewer, Client: c, Machine: machine, Interval: time.Second, Shell: page.Shell{}})
	if s := partOf[summaryPart](t, partsOf(t, get(t, h, "/run/"+id)), "summary"); s.Defined == nil || s.Defined.Href != "/machines?at=%2Fhouse%2Fdoor" || s.Defined.Location != "/house/door" || len(asked) == 0 || asked[0] != "/house/door []" {
		t.Errorf("the run's page asked for its machine as %v, and links to %+v", asked, s.Defined)
	}

	// A UI that acts as no client reads no title, and names the run by
	// its key.
	h = New(Config{List: &listed{from: viewer}, Lister: viewer, Interval: time.Second, Shell: page.Shell{}})
	list, body = get(t, h, "/runs"), get(t, h, "/run/"+id)
	if l := lineOf(list); l.Name != "/house/door#door:7" || l.Key != "" || l.Titled || l.Tip != "/house/door#door:7\n"+id || strings.Contains(list+body, "door for") {
		t.Errorf("with no client the run is not named by its address: %+v", l)
	}

	// Nor does a UI acting as another client, on the same store.
	other, err := identity.New("other-client", identity.Client)
	if err != nil {
		t.Fatal(err)
	}
	h = New(Config{List: &listed{from: viewer}, Lister: viewer, Client: client.New(other, l.Client.Controller, l.Client.Store), Interval: time.Second, Shell: page.Shell{}})
	list, body = get(t, h, "/runs"), get(t, h, "/run/"+id)
	if l := lineOf(list); l.Name != "/house/door#door:7" || l.Titled || l.Tip != "/house/door#door:7\n"+id || strings.Contains(list+body, "door for") {
		t.Errorf("another client's run is not named by its address: %+v", l)
	}

	// Each title is read once while the run is listed, though its head
	// moves on, and forgotten once it is not listed.
	runs, err := (&listed{from: viewer}).Runs()
	if err != nil {
		t.Fatal(err)
	}
	kept, before := &titles{}, counted.reads.Load()
	if _, _, err := kept.of(ctx, c, runs); err != nil {
		t.Fatal(err)
	}
	once := counted.reads.Load()
	got, facts, err := kept.of(ctx, c, runs)
	if err != nil || counted.reads.Load() != once || once == before {
		t.Errorf("the titles were read %d times, then %d more: %v", once-before, counted.reads.Load()-once, err)
	}
	if i := slices.IndexFunc(got, func(r *client.Run) bool { return r.ID == id }); i < 0 || got[i].Title != "door for zummed" || runs[i].Title != "" {
		t.Errorf("the listed runs are titled %+v", got)
	}
	if f := facts[id]; f.Tree != "/house" || f.Lifetime != "keyed" || f.Called {
		t.Errorf("what is fixed of the door is %+v", f)
	}
	for _, r := range runs {
		r.Step++
	}
	if _, _, err := kept.of(ctx, c, runs); err != nil || counted.reads.Load() != once {
		t.Errorf("a head that moved on had its title read %d more times: %v", counted.reads.Load()-once, err)
	}
	if _, _, err := kept.of(ctx, c, nil); err != nil {
		t.Fatal(err)
	}
	if len(kept.read) != 0 {
		t.Errorf("the titles of runs no longer listed are kept: %v", kept.read)
	}
}

func Test_ui_runs_a_child_is_named_by_its_title(t *testing.T) {
	// A child with a title is named by it on its row and in Children, and
	// one with none by its machine, though it is at its parent's location.
	conversation := newRun("c-client/1", "conversation", "statechart", "running", time.Hour, 0, func(r *client.Run) { r.Location, r.Key = "/acme/conversation", "slack:D1:U1:support" })
	titled := newRun("c-client/2", "turn", "flow", "running", time.Minute, 0, func(r *client.Run) {
		r.Parent, r.Location, r.Title = conversation.ID, "/acme/conversation", "Zummed: hello"
	})
	bare := newRun("c-client/4", "reply", "flow", "running", 3*time.Minute, 0, func(r *client.Run) { r.Parent, r.Location = conversation.ID, "/acme/conversation" })
	v := listOf([]*client.Run{conversation, titled, bare}, noSteps, nil, narrowing{}, at, "")
	var names []string
	for _, r := range v.Busy.Lines[0].Rows[1:] {
		names = append(names, r.Name)
	}
	if got := strings.Join(names, ", "); got != "reply, Zummed: hello" || v.Busy.Lines[0].Name != "/acme/conversation#slack:D1:U1:support" {
		t.Errorf("the line %s unfolds to rows named %s", v.Busy.Lines[0].Name, got)
	}
	// A keyed run with a title is named by it, followed by its key.
	dm := newRun("c-client/5", "conversation", "statechart", "running", time.Hour, 0, func(r *client.Run) {
		r.Location, r.Key, r.Title = "/acme/conversation", "slack:D2:U1:support", "slack dm: hello"
	})
	for _, c := range []struct {
		r              *client.Run
		name, key, tip string
	}{{titled, "Zummed: hello", "", "Zummed: hello\n/acme/conversation\nc-client/2"}, {bare, "reply", "", "/acme/conversation\nc-client/4"}, {conversation, "/acme/conversation#slack:D1:U1:support", "", "/acme/conversation#slack:D1:U1:support\nc-client/1"}, {dm, "slack dm: hello", "#slack:D2:U1:support", "slack dm: hello\n/acme/conversation#slack:D2:U1:support\nc-client/5"}} {
		if got := childOf(c.r, at); got.Name != c.name || got.Key != c.key || got.Tip != c.tip || got.Machine != c.r.Machine {
			t.Errorf("Children lists %s as %+v", c.r.ID, got)
		}
	}
}

// submit records a directory of files as a tree at prefix, and waits until
// the controller has taken it.
func submit(t *testing.T, l *client.Local, prefix string, files map[string]string) {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tree, err := client.ReadTree(dir, prefix)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range tree.Machines {
		if m.Problem != nil {
			t.Fatalf("%s: %v", m.Path, m.Problem)
		}
	}
	ctx := context.Background()
	message, err := l.Submit(ctx, tree, 0)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := message.Wait(ctx)
	if err != nil || !receipt.Taken {
		t.Fatalf("the submit was not taken: %+v %v", receipt, err)
	}
}

// waitFor waits until the store holds a run that matches, and gives its ID.
func waitFor(t *testing.T, c *client.Client, match func(*client.Run) bool) string {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; {
		runs, err := c.List(context.Background(), client.Filter{Finished: true})
		for _, r := range runs {
			if match(r) {
				return r.ID
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no run came to match: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// finished waits until the run with the ID has ended.
func finished(t *testing.T, c *client.Client, id string) *client.Run {
	t.Helper()
	r, err := c.Wait(context.Background(), id, client.LocalInterval)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// groupOf gives the address from which a run's page reads the rows of the
// group of the row that says text, as runs.js writes it.
func groupOf(t *testing.T, body, text string) string {
	t.Helper()
	for _, r := range allRows(partOf[stepsPart](t, partsOf(t, body), "steps").Rows) {
		if r.Trace != nil && strings.Contains(r.Said(), text) {
			return fmt.Sprintf("/run/%s/group?row=%s&depth=%d", r.Run.ID, url.QueryEscape(r.Key), r.Depth)
		}
	}
	t.Fatalf("no group says %s:\n%s", text, body)
	return ""
}

// rowsAnswered reads the rows the UI answered for a group.
func rowsAnswered(t *testing.T, h http.Handler, address string) []stepRow {
	t.Helper()
	return decoded[[]stepRow](t, []byte(get(t, h, address)))
}

func Test_ui_runs_a_send_shows_the_rows_it_caused(t *testing.T) {
	l, viewer, _ := local(t)
	ctx := context.Background()
	submit(t, l, "/house", map[string]string{
		"room.yaml": "statechart: room\nlifetime: keyed\ninitial: open\nstates:\n  open:\n    on:\n      knock: open\n      leave: closed\n  closed: { end: done }\n",
		"desk.yaml": `statechart: desk
allow: [send:room]
initial: first
states:
  first:
    entry:
      send:
        - { to: { at: room, key: "1" }, event: knock, data: { by: ana } }
    timers: { pause: 1s }
    on: { pause: second }
  second:
    entry:
      send:
        - { to: { at: room, key: "1" }, event: leave }
    timers: { pause: 1s }
    on: { pause: last }
  last: { end: done }
`})
	opened, err := l.Start(ctx, client.Start{At: "/house/desk"})
	if err != nil {
		t.Fatal(err)
	}
	desk := opened.Run
	finished(t, l.Client, desk)
	room := waitFor(t, viewer, func(r *client.Run) bool { return r.Location == "/house/room" && r.HasEnded() })

	h := New(Config{List: &listed{from: viewer}, Lister: viewer, Client: l.Client, Interval: time.Second, Shell: page.Shell{}})
	body := get(t, h, "/run/"+desk)
	rows := partOf[stepsPart](t, partsOf(t, body), "steps").Rows
	if !slices.ContainsFunc(allRows(rows), func(r stepRow) bool { return r.Trace != nil && r.Trace.Run.ID == room }) {
		t.Errorf("the desk's page does not fold the room's rows into its sends: %+v", rows)
	}
	if found, _ := saying(rows, "entered closed", ""); found {
		t.Errorf("the desk's page holds the room's rows before they are read")
	}
	depth1 := func(rows []stepRow) bool {
		return slices.ContainsFunc(rows, func(r stepRow) bool { return r.Depth == 1 })
	}
	started := rowsAnswered(t, h, groupOf(t, body, "knock to /house/room#1 · started room"))
	if by, _ := saying(started, "started by", ""); !by || !depth1(started) {
		t.Errorf("the group of the send that started the room is %+v", started)
	}
	if _, named := saying(started, "knock from", "knock"); !named {
		t.Errorf("the group of the send that started the room does not name the knock")
	}
	if found, _ := saying(started, "leave from", ""); found {
		t.Errorf("the group of the first send holds the second: %+v", started)
	}
	if found, _ := saying(started, "⇠ knock from /house/desk", ""); !found {
		t.Errorf("the room's row of the knock does not say who sent it: %+v", started)
	}
	left := rowsAnswered(t, h, groupOf(t, body, "leave to /house/room#1 · room"))
	_, leave := saying(left, "leave from", "leave")
	_, closed := saying(left, "entered closed", "closed")
	if by, _ := saying(left, "started by", ""); !leave || !closed || by {
		t.Errorf("the group of the second send is not the room from the step that took it: %+v", left)
	}

	// Another client reads neither run, and its page offers no group.
	other, err := identity.New("other-client", identity.Client)
	if err != nil {
		t.Fatal(err)
	}
	h = New(Config{List: &listed{from: viewer}, Lister: viewer, Client: client.New(other, viewer.Controller, viewer.Store), Interval: time.Second, Shell: page.Shell{}})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", groupOf(t, body, "leave to"), nil))
	if w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "closed") {
		t.Errorf("another client read the group, %d:\n%s", w.Code, w.Body.String())
	}

	// A send's group holds the steps the send caused: the step that took
	// it, and the steps that took the timers, jobs and runs those steps
	// asked for, and nothing another send caused.
	key := "1"
	knocked := run.Cause{Run: desk, Step: 2}
	elsewhere := run.Cause{Run: "lab-client/9", Step: 4}
	from := &machine.Address{At: "/house/desk", Run: desk}
	entries := []client.Entry{
		{ID: room, Step: 1, Time: at, Events: []run.Arrived{{Event: machine.Event{Name: "start"}, Cause: run.Cause{Client: "a-client", Message: "m"}}}},
		{ID: room, Step: 2, Time: at, Events: []run.Arrived{{Event: machine.Event{Name: "knock", Sender: from}, Cause: knocked}},
			Asks: []run.Ask{{Kind: run.AskWake, What: "timer.pause"}, {Kind: run.AskChild, Name: "open", Child: "a-client/8"}}},
		{ID: room, Step: 3, Time: at, Events: []run.Arrived{{Event: machine.Event{Name: "knock", Sender: &machine.Address{At: "/house/hall", Key: &key, Run: "lab-client/9"}}, Cause: elsewhere}},
			Asks: []run.Ask{{Kind: run.AskScript, Name: "look"}}},
		{ID: room, Step: 4, Time: at, Events: []run.Arrived{{Event: machine.Event{Name: "timer", From: "pause"}}}},
		{ID: room, Step: 5, Time: at, Events: []run.Arrived{{Event: machine.Event{Name: "done", From: "look"}}}},
		{ID: room, Step: 6, Time: at, Events: []run.Arrived{{Event: machine.Event{Name: "done", From: "a-client/8"}, Cause: run.Cause{Run: "a-client/8", Step: 3}}}},
	}
	byID := map[string]*client.Run{room: {ID: room, Machine: "room", Type: "statechart"}}
	caused := causedBy(knocked, room, entries, byID)
	steps := slices.Sorted(maps.Keys(caused))
	if fmt.Sprint(steps) != "[2 4 6]" {
		t.Errorf("the send's group holds the rows of steps %v", steps)
	}
}

func Test_ui_runs_a_send_shows_the_timer_its_step_set(t *testing.T) {
	l, viewer, _ := local(t)
	ctx := context.Background()
	submit(t, l, "/house", map[string]string{
		"room.yaml": `statechart: room
lifetime: keyed
initial: open
states:
  open:
    on: { knock: waiting }
  waiting:
    timers: { bell: 1s }
    on: { bell: closed }
  closed: { end: done }
`,
		"desk.yaml": `statechart: desk
allow: [send:room]
initial: first
states:
  first:
    entry:
      send:
        - { to: { at: room, key: "1" }, event: knock }
    timers: { pause: 1s }
    on: { pause: last }
  last: { end: done }
`})
	started, err := l.Start(ctx, client.Start{At: "/house/desk"})
	if err != nil {
		t.Fatal(err)
	}
	desk := started.Run
	finished(t, l.Client, desk)
	waitFor(t, viewer, func(r *client.Run) bool { return r.Location == "/house/room" && r.HasEnded() })

	h := New(Config{List: &listed{from: viewer}, Lister: viewer, Client: l.Client, Interval: time.Second, Shell: page.Shell{}})
	knocked := rowsAnswered(t, h, groupOf(t, get(t, h, "/run/"+desk), "knock to /house/room#1 · started room"))
	_, set := saying(knocked, "timer bell set", "bell")
	_, fired := saying(knocked, "timer bell fired", "bell")
	_, closed := saying(knocked, "entered closed", "closed")
	if !set || !fired || !closed {
		t.Errorf("the knock's group does not hold the steps of the timer its step set: %+v", knocked)
	}
}

func Test_ui_runs_a_call_shows_the_run_it_called(t *testing.T) {
	l, viewer, _ := local(t)
	ctx := context.Background()
	submit(t, l, "/lab", map[string]string{
		"trip.yaml":    "flow: trip\nallow: [send:weather]\nstages:\n  forecast:\n    job: { call: weather, input: { days: 2 } }\noutput: ${stages.forecast.output}\n",
		"weather.yaml": "flow: weather\ntitle: weather for ${input.days} days\nstages:\n  look:\n    job: { script: ./look.js, input: \"${input}\" }\noutput: ${stages.look.output}\n",
		"look.js":      "return { temp: 12, days: input.days }",
	})
	started, err := l.Start(ctx, client.Start{At: "/lab/trip"})
	if err != nil {
		t.Fatal(err)
	}
	trip := started.Run
	if r := finished(t, l.Client, trip); r.Status != "done" {
		t.Fatalf("the trip ended %s: %s", r.Status, r.Error)
	}
	weather := waitFor(t, viewer, func(r *client.Run) bool { return r.Location == "/lab/weather" && r.HasEnded() })

	h := New(Config{List: &listed{from: viewer}, Lister: viewer, Client: l.Client, Interval: time.Second, Shell: page.Shell{}})
	body := get(t, h, "/run/"+trip)
	group := rowsAnswered(t, h, groupOf(t, body, "called /lab/weather · weather"))
	by, _ := saying(group, "started by", "")
	look, named := saying(group, "stage look done", "look")
	if !by || !look || !named || !slices.ContainsFunc(group, func(r stepRow) bool { return r.Run.ID == weather && r.Depth == 1 }) {
		t.Errorf("the call's group does not show the weather's rows: %+v", group)
	}
	var call *trace
	for _, r := range allRows(partOf[stepsPart](t, partsOf(t, body), "steps").Rows) {
		if r.Trace != nil && r.Trace.Call {
			call = r.Trace
		}
	}
	if call == nil || call.Run.Title != "weather for 2 days" || call.Status != "done" {
		t.Errorf("the call's row does not end with the called run's title and status: %+v", call)
	}
	// A group opened inside another is one level below the row that opened
	// it, however deep that row is.
	deep := rowsAnswered(t, h, strings.Replace(groupOf(t, body, "called /lab/weather · weather"), "depth=0", "depth=3", 1))
	if !slices.ContainsFunc(deep, func(r stepRow) bool { return r.Depth == 4 }) || slices.ContainsFunc(deep, func(r stepRow) bool { return r.Depth == 1 }) {
		t.Errorf("a group opened at depth 3 is not at depth 4: %+v", deep)
	}

	// The weather's page begins with the trip, which called it.
	if path := partOf[[]link](t, partsOf(t, get(t, h, "/run/"+weather)), "path"); len(path) < 2 || path[0].ID != trip || path[1].Sent != "a call" {
		t.Errorf("the called run's path does not begin with the call: %+v", path)
	}
}

func Test_ui_runs_follow_returns_to_the_newest_row(t *testing.T) {
	// A running run's Steps have Follow, hidden until the person selects a
	// row other than the newest; an ended run's have none. The script shows
	// it when the selection stops following and follows again on a press.
	for _, c := range []struct {
		status string
		follow bool
	}{{"running", true}, {"done", false}} {
		parts := runParts(runView{Run: newRun("a-client/1", "conversation", "statechart", c.status, time.Hour, 0, nil), Mine: true, Reads: true})
		if parts.Steps == nil || parts.Steps.Ended != !c.follow {
			t.Errorf("a %s run's Steps are sent as %+v", c.status, parts)
		}
	}
	// On the page, Follow selects the newest row: see run_test.js.
}

func Test_ui_runs_steps_say_why_the_record_is_not_followed(t *testing.T) {
	// A follow of the record that fails is kept, the page is told, and
	// Steps are sent with why.
	rec := newRecord()
	told := rec.Changed()
	rec.fail(fmt.Errorf("the record of a-client/1 cannot be read: permission denied"))
	select {
	case <-told:
	default:
		t.Error("the page was not told the follow failed")
	}
	parts := runParts(runView{Run: newRun("a-client/1", "conversation", "statechart", "running", time.Hour, 0, nil), Mine: true, Reads: true, Failed: rec.failure()})
	if parts.Steps == nil || parts.Steps.Failed != "the record of a-client/1 cannot be read: permission denied" {
		t.Errorf("the Steps of a run whose follow failed are sent as %+v", parts.Steps)
	}
	// On the page, Steps show it: see run_test.js.
}

func Test_ui_runs_a_run_links_to_its_machine(t *testing.T) {
	// A root's machine is its location's file; a child's is its root's,
	// unfolded down the cards of the jobs that started each child. A run
	// whose machine, or one above it, was made while running has none, nor
	// does a run whose facts are not read.
	runs := []*client.Run{
		newRun("a-client/1", "away", "flow", "done", time.Hour, 0, func(r *client.Run) { r.Location = "/home/schedules/away" }),
		newRun("a-client/2", "pause", "statechart", "done", time.Hour, 0, func(r *client.Run) { r.Parent, r.Location = "a-client/1", "/home/schedules/away" }),
		newRun("a-client/3", "nap", "flow", "done", time.Hour, 0, func(r *client.Run) { r.Parent, r.Location = "a-client/2", "/home/schedules/away" }),
		newRun("a-client/4", "made", "flow", "done", time.Hour, 0, func(r *client.Run) { r.Parent, r.Location = "a-client/1", "/home/schedules/away" }),
		newRun("b-client/5", "boiler", "statechart", "running", time.Hour, 0, func(r *client.Run) { r.Location = "/home/devices/boiler" }),
	}
	byID := map[string]*client.Run{}
	for _, r := range runs {
		byID[r.ID] = r
	}
	facts := map[string]fixed{"a-client/1": {}, "a-client/2": {Job: "pause#1"}, "a-client/3": {Job: "doze.nap"}, "a-client/4": {Job: "make", Made: true}}
	for _, c := range []struct {
		id, root, cards string
	}{{"a-client/1", "a-client/1", ""}, {"a-client/2", "a-client/1", "pause"}, {"a-client/3", "a-client/1", "pause doze"}, {"a-client/4", "", ""}, {"b-client/5", "", ""}} {
		root, cards := cardsOf(c.id, byID, facts)
		if got := ""; root != nil {
			got = root.ID
			if got != c.root || strings.Join(cards, " ") != c.cards {
				t.Errorf("%s is shown at %s with the cards %v", c.id, got, cards)
			}
		} else if c.root != "" {
			t.Errorf("%s is shown at no machine", c.id)
		}
	}

	// The link is beside the run's address and in the head of its
	// drawing, with a tooltip that the definition is as it is recorded now.
	d := &definedAt{Href: "/machines?at=%2Fhome%2Fschedules%2Faway&open=pause", Location: "/home/schedules/away", Cards: "pause"}
	summaryOf := func(v runView) SummaryPart { return runParts(v).Summary }
	if got := summaryOf(runView{Run: runs[1], Defined: d}).Defined; got != d {
		t.Errorf("the run's head does not link to its machine: %v", got)
	}
	view, err := json.Marshal(shown{Row: &stepRow{Run: link{ID: "a-client/2", Machine: "pause"}}, Defined: d})
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[shown](t, view).Defined; got == nil || *got != *d {
		t.Errorf("the head of the run's drawing does not link to its machine: %s", view)
	}
	if !strings.Contains(string(script), "the definition recorded there now, on the Machines page; the drawing here is the definition this run started with") {
		t.Errorf("the link to a run's machine does not say the definition is as it is recorded now")
	}
	if got := summaryOf(runView{Run: runs[0]}).Defined; got != nil {
		t.Errorf("a run with no machine to show links to one: %v", got)
	}
}

// An agent's job for a toolkit, its open or a call of one of its tools, is
// marked as the agent's tool it goes through, which is the card the drawing
// has.
func Test_ui_runs_agent_marks_a_toolkits_jobs_as_its_tool(t *testing.T) {
	call := &machine.Job{Name: "net_show", Tool: map[string]any{"toolkit": "net", "name": "show"}}
	entries := []client.Entry{{ID: "a-client/1", Step: 1, Asks: []run.Ask{
		{Kind: run.AskChild, Name: "open#1", Child: "a-client/2", Job: &machine.Job{Name: "open", Tool: map[string]any{"toolkit": "net", "open": true}}},
		{Kind: run.AskChild, Name: "net_show#1", Child: "a-client/3", Job: call},
		{Kind: run.AskScript, Name: "add#1", Job: &machine.Job{Name: "add", Tool: map[string]any{"name": "add"}}},
	}}}
	byID := map[string]*client.Run{"a-client/1": {ID: "a-client/1", Machine: "helper", Type: "agent"}}
	st := &client.State{Jobs: []client.Job{{Name: call.Name}}}
	m := marksOf("a-client/1", entries, "running", st, byID)
	if got := strings.Join(m.Steps[0].Asked, " "); got != "net net add" {
		t.Errorf("the step asked for: %s", got)
	}
	if got := strings.Join(m.Going, " "); got != "net" {
		t.Errorf("the jobs going are: %s", got)
	}
}

// narrowedTo is the narrowing of an address that reads.
func narrowedTo(t *testing.T, q url.Values) narrowing {
	t.Helper()
	n, err := narrowingOf(q)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// A client that a file's read: lists is shown the run as the command line
// shows it: its record and what it waits on. One whose key cannot open the
// run's steps is shown what `corbie run show` gives it, the head alone.
func Test_ui_runs_a_listed_client_reads_the_run(t *testing.T) {
	ctx := context.Background()
	l, err := client.NewLocal(ctx, permission.Layer{Allow: []string{"all"}}, func(string, error) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)
	l.Controller.AnyRunner = true
	as := func(id *identity.Identity) *client.Client {
		return client.New(id, l.Controller.ID.Card, l.Memory.As(store.Party{Kind: store.Client, Name: id.Name, Controller: l.Controller.ID.Name}))
	}
	trusted, err := identity.New("wall", identity.Client)
	if err != nil {
		t.Fatal(err)
	}
	if err := identity.WriteTrust(ctx, l.Controller.Store, l.Controller.ID, identity.Trust{Card: trusted.Card}); err != nil {
		t.Fatal(err)
	}
	draft, err := machine.Parse([]byte(strings.Replace(review, "statechart: review\n", "statechart: review\nread: [client:wall]\n", 1)),
		machine.Given(map[string]string{"write.js": "return 'a draft'"}))
	if err != nil {
		t.Fatal(err)
	}
	id, err := l.Run(ctx, draft, client.Start{})
	if err != nil {
		t.Fatal(err)
	}
	wall := as(trusted)
	waitFor(t, wall, func(r *client.Run) bool { return r.ID == id && len(r.Tickets) == 1 })

	h := New(Config{List: &listed{from: wall}, Lister: wall, Client: wall, Interval: time.Second, Shell: page.Shell{}})
	parts := partsOf(t, get(t, h, "/run/"+id))
	if _, ok := parts["steps"]; !ok {
		t.Errorf("a listed client is shown no steps: %v", slices.Sorted(maps.Keys(parts)))
	}
	if summary := partOf[map[string]any](t, parts, "summary"); summary["Cancel"] != nil {
		t.Errorf("a listed client is offered the tree's client's cancel: %v", summary)
	}
	waits := partOf[waitsPart](t, parts, "waits")
	if !slices.ContainsFunc(waits.Waits, func(w wait) bool { return w.Job != nil || w.Value != "" || strings.HasPrefix(w.Text, "ticket") }) {
		t.Errorf("a listed client is not shown what the run waits on: %+v", waits.Waits)
	}

	// The same name with another key: the steps were sealed to the key the
	// controller trusts.
	replaced, err := identity.New("wall", identity.Client)
	if err != nil {
		t.Fatal(err)
	}
	stale := as(replaced)
	shown, err := stale.Show(ctx, id)
	if err != nil || shown.Status != "running" || shown.Title != "" || shown.Input != nil {
		t.Fatalf("run show gives a client whose key opens no step %+v, %v", shown, err)
	}
	h = New(Config{List: &listed{from: stale}, Lister: stale, Client: stale, Interval: time.Second, Shell: page.Shell{}})
	parts = partsOf(t, get(t, h, "/run/"+id))
	if summary := partOf[map[string]any](t, parts, "summary"); summary["Status"] != shown.Status {
		t.Errorf("the page of a run whose steps the client cannot open shows %v", summary)
	}
	if s, ok := parts["shown"]; ok {
		t.Errorf("the page shows a record the client cannot open: %s", s)
	}
	for _, w := range partOf[waitsPart](t, parts, "waits").Waits {
		if w.Job != nil || w.Value != "" {
			t.Errorf("the page shows a job or a ticket's value the client cannot open: %+v", w)
		}
	}
}
