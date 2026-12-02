package client

import (
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/machine"
)

// turnStandIn is the script that stands in for an agent's turn: it gives
// the model's reply for the turn it is on, which it counts from the
// replies already in the conversation it is handed.
const turnStandIn = `const replies = %s
const said = require("agents").conversation(input)
let turns = 0
for (const part of said) if (part.role === "assistant") turns++
if (turns >= replies.length) throw new Error("the stand-in for turn has no reply for turn " + (turns + 1))
const r = replies[turns]
const answer = { role: "assistant", content: r.text || "", calls: r.calls || [] }
return {
  turn: blobs.make((input.add || []).concat([answer]), { type: "application/json" }),
  text: answer.content,
  calls: answer.calls,
  stop: answer.calls.length ? "tools" : "end",
  usage: { input: 1, output: 1 },
}
`

// script is the source of a stand-in's script. Its files are read from dir.
func (s *StandIn) script(dir string) (string, error) {
	if s.Replies != nil {
		replies, err := json.Marshal(s.Replies)
		return fmt.Sprintf(turnStandIn, replies), err
	}
	var source strings.Builder
	for _, e := range s.Emit {
		name, _ := json.Marshal(e.Name)
		data, err := json.Marshal(e.Data)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&source, "emit(%s, %s)\n", name, data)
	}
	switch {
	case s.Failure == machine.StatusTimeout:
		// The job is given no time, so its runner ends it.
		source.WriteString("while (true) {}\n")
	case s.Failure == machine.StatusDenied:
		// The stand-in has no permission, so its runner refuses the call.
		source.WriteString("env.get(\"STAND_IN\")\n")
	case s.Error != nil:
		text, _ := json.Marshal(*s.Error)
		fmt.Fprintf(&source, "throw %s\n", text)
	default:
		var output any
		if err := s.Output.Decode(&output); err != nil {
			return "", err
		}
		files, closeAll, err := inputFiles(dir, s.Files)
		defer closeAll()
		if err != nil {
			return "", err
		}
		if output, err = WithFiles(output, files); err != nil {
			return "", err
		}
		text, err := asSource(output)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&source, "return %s\n", text)
	}
	return source.String(), nil
}

// asSource writes a stand-in's output as a script gives it: data as JSON,
// and a file as a blob made of its bytes.
func asSource(v any) (string, error) {
	switch v := v.(type) {
	case InputFile:
		data, err := io.ReadAll(v.Contents)
		return fmt.Sprintf("blobs.make(crypto.decode(%q), { type: %q })", base64.StdEncoding.EncodeToString(data), blob.TypeOf(v.Name)), err
	case map[string]any:
		var fields []string
		for _, name := range slices.Sorted(maps.Keys(v)) {
			key, _ := json.Marshal(name)
			value, err := asSource(v[name])
			if err != nil {
				return "", err
			}
			fields = append(fields, string(key)+": "+value)
		}
		return "{" + strings.Join(fields, ", ") + "}", nil
	case []any:
		var items []string
		for _, item := range v {
			value, err := asSource(item)
			if err != nil {
				return "", err
			}
			items = append(items, value)
		}
		return "[" + strings.Join(items, ", ") + "]", nil
	}
	text, err := json.Marshal(v)
	return string(text), err
}

// inputFiles opens the file at each place, its path read from dir, and
// gives what closes them all. An absolute path is refused.
func inputFiles(dir string, paths map[string]string) (map[string]InputFile, func(), error) {
	var opened []*os.File
	closeAll := func() {
		for _, file := range opened {
			_ = file.Close()
		}
	}
	files := map[string]InputFile{}
	for place, path := range paths {
		if filepath.IsAbs(path) {
			return nil, closeAll, fmt.Errorf("%q is absolute: a file is named from the test file's directory", path)
		}
		file, err := os.Open(filepath.Join(dir, path))
		if err != nil {
			return nil, closeAll, err
		}
		opened = append(opened, file)
		files[place] = InputFile{Name: filepath.Base(path), Contents: file}
	}
	return files, closeAll, nil
}

// jobNamed gives the name of the job at a place of a definition: its
// stage's, state's, tool's or hook's, or turn, decide or job.
func jobNamed(place string) string {
	parts := strings.Split(place, ".")
	switch {
	case parts[0] == "hooks":
		return parts[1]
	case len(parts) > 1 && parts[len(parts)-1] == "job":
		return parts[len(parts)-2]
	}
	return parts[len(parts)-1]
}

// placedJob is a job of a machine of a case's tree, at its place.
type placedJob struct {
	draft *machine.Draft
	place string
}

// standIns puts each stand-in in place of the job it names, in the tested
// machine and every machine it runs: by its file, and at a location of the
// tree a send or a call names. With no tested machine, every machine of the
// tree is visited. A name no job has, and a name the jobs of two machines
// have, is a problem.
func standIns(tree *Tree, tested *Machine, jobs map[string]*StandIn, dir string) error {
	if len(jobs) == 0 {
		return nil
	}
	// The jobs of each name, and the machines they are of: a file read
	// twice, alone and as another's child, is one machine.
	found := map[string][]placedJob{}
	machines := map[string][]string{}
	// A machine run by a job stood in for does not run.
	seen := map[*machine.Draft]bool{}
	at := map[string]*machine.Draft{}
	for _, m := range tree.Machines {
		at[m.Location] = m.Draft
	}
	var visit func(d *machine.Draft)
	visit = func(d *machine.Draft) {
		if d == nil || seen[d] {
			return
		}
		seen[d] = true
		for _, send := range machine.Sends(d.Definition) {
			place := strings.TrimSuffix(strings.TrimSuffix(send.Place, ".send.to"), ".call")
			if send.Job != nil && jobs[jobNamed(place)] != nil {
				continue
			}
			if to := send.To; to.Expr == "" && to.Run == "" && !machine.HasExpr(to.At) {
				visit(at[machine.Resolve(tree.Prefix, to.At)])
			}
		}
		for _, job := range machine.Jobs(d.Definition) {
			name := jobNamed(job.Place)
			if jobs[name] == nil {
				visit(d.Children[job.Job.Machine])
				continue
			}
			one := fmt.Sprintf("%s (%s)", d.Definition.Name, job.Place)
			if !slices.Contains(machines[name], one) {
				machines[name] = append(machines[name], one)
			}
			found[name] = append(found[name], placedJob{d, job.Place})
		}
	}
	if tested != nil {
		visit(tested.Draft)
	} else {
		for _, m := range tree.Machines {
			visit(m.Draft)
		}
	}
	var wrong []string
	for _, name := range slices.Sorted(maps.Keys(jobs)) {
		switch len(machines[name]) {
		case 0:
			wrong = append(wrong, fmt.Sprintf("jobs.%s: no job of the machines of the case is named %s", name, name))
			continue
		case 1:
		default:
			wrong = append(wrong, fmt.Sprintf("jobs.%s: the machines %s each have a job named %s; a stand-in names a job one machine has",
				name, strings.Join(slices.Sorted(slices.Values(machines[name])), " and "), name))
			continue
		}
		source, err := jobs[name].script(dir)
		if err != nil {
			return fmt.Errorf("jobs.%s: %w", name, err)
		}
		for _, j := range found[name] {
			if err := standIn(j.draft, j.place, name, source, jobs[name].Failure == machine.StatusTimeout); err != nil {
				return err
			}
		}
	}
	if len(wrong) > 0 {
		return fmt.Errorf("%s", strings.Join(wrong, "\n"))
	}
	return nil
}

// standIn puts a script in place of the job at a place of a definition. The
// job keeps its input and what its hooks and its restart read, and loses
// what it did and the permissions it did it with. With noTime it is given
// no time to run in.
func standIn(d *machine.Draft, place, name, source string, noTime bool) error {
	file := "stand-in:" + name + ".js"
	if d.Files == nil {
		d.Files = map[string][]byte{}
	}
	if d.Definition.Scripts == nil {
		d.Definition.Scripts = map[string]blob.Ref{}
	}
	d.Files[file] = []byte(source)
	d.Definition.Scripts[file] = blob.Ref{}
	if hook, ok := strings.CutPrefix(place, "hooks."); ok {
		h := d.Definition.Hooks[strings.Split(hook, ".")[0]]
		for _, job := range []**machine.JobSpec{&h.Before, &h.After} {
			if *job != nil {
				was := *job
				*job = &machine.JobSpec{Script: file, Input: was.Input, Approve: was.Approve, Meta: was.Meta,
					Restart: was.Restart, Timeout: was.Timeout}
				if noTime {
					(*job).Timeout = "1ms"
				}
			}
		}
		return nil
	}
	var body map[string]any
	if err := json.Unmarshal(d.Definition.Body, &body); err != nil {
		return err
	}
	parts := strings.Split(place, ".")
	if parts[0] == "tools" && len(parts) == 2 {
		parts = append(parts, "job") // an entry that names a machine holds its job
	}
	holder := body
	for _, part := range parts[:len(parts)-1] {
		next, ok := holder[part].(map[string]any)
		if !ok {
			return fmt.Errorf("jobs.%s: no job is at %s", name, place)
		}
		holder = next
	}
	last := parts[len(parts)-1]
	was, _ := holder[last].(map[string]any)
	job := map[string]any{"script": file}
	for _, kept := range []string{"input", "approve", "meta", "restart", "timeout"} {
		if v, ok := was[kept]; ok {
			job[kept] = v
		}
	}
	if noTime {
		job["timeout"] = "1ms"
	}
	holder[last] = job
	written, err := json.Marshal(body, json.Deterministic(true))
	if err != nil {
		return err
	}
	d.Definition.Body = written
	if problems, _ := machine.Check(d.Definition); len(problems) > 0 {
		return fmt.Errorf("jobs.%s: the machine %s with the stand-in: %w", name, d.Definition.Name, problems)
	}
	return nil
}
