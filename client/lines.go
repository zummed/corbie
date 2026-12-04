package client

import (
	"encoding/json/v2"
	"fmt"
	"unicode/utf8"

	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/run"
)

// A Line is one line of an entry of a record, in words: what the command
// line prints of it, and the UI's page of a run shows.
type Line struct {
	// Way is "emit" for something a job emitted, "in" for an event the step
	// received, "out" for something it asked for, and "end" for the status
	// the run ended with.
	Way  string
	Text string
}

// Lines gives an entry of a record as lines. A note the run wrote itself is
// given once, as what the step asked for, and an entry that holds only
// notes ends the run with no line: the run had ended before.
func (entry Entry) Lines() []Line {
	if entry.Step == 0 {
		data, _ := json.Marshal(entry.Data, json.Deterministic(true))
		text := string(data)
		if s, ok := entry.Data.(string); ok {
			text = s
		}
		return []Line{{Way: "emit", Text: fmt.Sprintf("%s %s: %s", entry.Job, entry.Name, text)}}
	}
	var out []Line
	notes := true // whether the entry holds nothing but notes
	for _, event := range entry.Events {
		if event.Own && event.Name == run.KindNote {
			continue // given once, as the note below
		}
		notes = false
		out = append(out, Line{Way: "in", Text: received(event)})
	}
	for _, ask := range entry.Asks {
		notes = notes && ask.Kind == run.AskNote
		if text := asked(&ask); text != "" {
			out = append(out, Line{Way: "out", Text: text})
		}
	}
	// A note that comes after the run has ended does not end it again.
	if entry.Status != run.Running && !notes {
		out = append(out, Line{Way: "end", Text: entry.Status})
	}
	return out
}

// SenderOf gives the address of the run or client that sent an event, as
// the command line writes it, or the event's From.
func SenderOf(ev machine.Event) string {
	switch from := ev.Sender; {
	case from == nil:
		return ev.From
	case from.Client != "":
		return "client:" + from.Client
	case from.Key != nil:
		return from.At + "#" + *from.Key
	}
	return ev.Sender.At
}

// received gives an event a step received, in words.
func received(event run.Arrived) string {
	line := event.Name
	if from := event.Sender; from != nil || event.From != "" {
		line += " from " + SenderOf(event.Event)
		if from != nil && from.Client == "" {
			line += " " + from.Run
		}
	}
	if principal := event.Cause.Principal; principal != "" {
		line += fmt.Sprintf(" for %q", principal)
	}
	if failed, _ := event.Data.(map[string]any); failed["refused"] != nil {
		// A refusal that reaches the run is given in full with the run,
		// once: each job it came from says only what was refused.
		return line + fmt.Sprintf(" denied: %v", failed["refused"])
	}
	if event.Data != nil {
		data, _ := json.Marshal(event.Data, json.Deterministic(true))
		line += " " + Clip(string(data))
	}
	return line
}

// asked gives what a step asked for, in words: nothing, for an ask a
// reader of the record is not told of.
func asked(ask *run.Ask) string {
	switch ask.Kind {
	case run.AskScript:
		return fmt.Sprintf("job %s: a script, on %s", ask.Name, ask.Runner)
	case run.AskChild:
		return fmt.Sprintf("job %s: a machine, %s", ask.Name, ask.Child)
	case run.AskCall:
		if ask.Undelivered {
			return fmt.Sprintf("job %s: a call to %s · undelivered: %s", ask.Name, SentTo(ask), ask.Why())
		}
		return fmt.Sprintf("job %s: a call to %s, %s", ask.Name, SentTo(ask), ask.RunSentTo())
	case run.AskCommand:
		return fmt.Sprintf("job %s: a command, %s", ask.Name, ask.Job.Command)
	case run.AskAnswer:
		if ask.Error != nil {
			return fmt.Sprintf("fail the job %s of %s: %s", ask.Answer, ask.To, ask.Error.Error)
		}
		return fmt.Sprintf("answer the job %s of %s", ask.Answer, ask.To)
	case run.AskCancel:
		return "cancel " + ask.Name
	case run.AskEvent:
		line := fmt.Sprintf("send %s to %s", ask.Event.Name, SentTo(ask))
		switch {
		case ask.Undelivered:
			line += " · undelivered: " + ask.Why()
		case ask.Run != "":
			line += " · started " + ask.Run
		case ask.Location != "":
			line += " · " + ask.To
		}
		return line
	case run.AskFail:
		if ask.Error.Refused != "" {
			return fmt.Sprintf("%s fails, denied: %s", ask.Name, ask.Error.Refused)
		}
		return fmt.Sprintf("%s fails: %s", ask.Name, ask.Error.Error)
	case run.AskHold:
		return fmt.Sprintf("hold %s for its hooks", ask.Name)
	case run.AskNote:
		return ask.Text
	}
	return ""
}

// Clip cuts a text shown in one line at 200 bytes, at the end of a
// character.
func Clip(text string) string {
	if len(text) <= 200 {
		return text
	}
	n := 200
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	return text[:n] + "…"
}

// Counted is a number of things in words: "1 run", "3 runs".
func Counted(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}
