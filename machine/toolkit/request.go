package toolkit

import (
	"fmt"
	"maps"
	"slices"
)

// A Request is what a run of a toolkit is asked, as its input's request:
// gives it. Toolkit is the path of names to a toolkit inside this one.
type Request struct {
	Do        string
	Toolkit   []string
	Tool      string
	Args      any
	State     any
	Responses any
	Said      string // what the caller says of the call, which a hook reads
}

// Value gives the request as a run's input holds it.
func (r Request) Value() map[string]any {
	v := map[string]any{"do": r.Do}
	if len(r.Toolkit) > 0 {
		v["toolkit"] = r.Toolkit
	}
	if r.Tool != "" {
		v["tool"] = r.Tool
	}
	if r.Do != Open {
		v["args"] = r.Args
	}
	if r.Do == Resume || r.Do == Cancel {
		v["state"] = r.State
	}
	if r.Responses != nil {
		v["responses"] = r.Responses
	}
	if r.Said != "" {
		v["said"] = r.Said
	}
	return v
}

// requestOf reads the request from a run's input, and says what is wrong
// with it.
func requestOf(input any) (*Request, error) {
	whole, _ := input.(map[string]any)
	written, ok := whole["request"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("a toolkit is given request: in its input, as { do: open } or { do: call, tool, args }")
	}
	for _, name := range slices.Sorted(maps.Keys(written)) {
		if !slices.Contains([]string{"do", "toolkit", "tool", "args", "state", "responses", "said"}, name) {
			return nil, fmt.Errorf("request.%s: a request holds do, toolkit, tool, args, state, responses and said", name)
		}
	}
	r := &Request{Args: written["args"], State: written["state"], Responses: written["responses"]}
	r.Do, _ = written["do"].(string)
	r.Tool, _ = written["tool"].(string)
	switch {
	case !slices.Contains([]string{Open, Call, Resume, Cancel}, r.Do):
		return nil, fmt.Errorf("request.do: a request's do is %s, %s, %s or %s", Open, Call, Resume, Cancel)
	case r.Do != Open && r.Tool == "":
		return nil, fmt.Errorf("request.tool: a %s names its tool", r.Do)
	case (r.Do == Resume || r.Do == Cancel) && r.State == nil:
		return nil, fmt.Errorf("request.state: a %s gives the state its call ended with", r.Do)
	}
	if said, written := written["said"]; written {
		text, isText := said.(string)
		if !isText || r.Do == Open {
			return nil, fmt.Errorf("request.said: this is a text, what the caller says of a call, a resume or a cancel")
		}
		r.Said = text
	}
	if path, written := written["toolkit"]; written {
		names, isList := path.([]any)
		r.Toolkit = []string{}
		for _, name := range names {
			text, _ := name.(string)
			isList = isList && text != ""
			r.Toolkit = append(r.Toolkit, text)
		}
		if !isList {
			return nil, fmt.Errorf("request.toolkit: this is a list of the names that lead to a toolkit inside this one")
		}
	}
	if r.Args == nil {
		r.Args = map[string]any{}
	}
	return r, nil
}

// An Item is one tool or toolkit an open gives: its kind, its name, its
// description and, for a tool, the shape of its arguments.
type Item struct {
	Kind        string         `json:"kind"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitzero"`
	Args        map[string]any `json:"args,omitzero"`
}

// ItemOf reads one item of an open's tools, and says what is wrong with
// it. A tool with no shape of its arguments takes an object.
func ItemOf(written any) (Item, error) {
	m, _ := written.(map[string]any)
	var e Item
	e.Kind, _ = m["kind"].(string)
	e.Name, _ = m["name"].(string)
	e.Description, _ = m["description"].(string)
	switch {
	case e.Kind != KindTool && e.Kind != KindToolkit:
		return Item{}, fmt.Errorf("kind: an item's kind is %s or %s", KindTool, KindToolkit)
	case e.Name == "":
		return Item{}, fmt.Errorf("name: an item has a name")
	}
	if e.Kind == KindTool {
		e.Args, _ = m["args"].(map[string]any)
		if e.Args == nil {
			e.Args = map[string]any{"type": "object"}
		}
	}
	return e, nil
}

// Value gives the item as an answer holds it.
func (e Item) Value() map[string]any {
	v := map[string]any{"kind": e.Kind, "name": e.Name, "description": e.Description}
	if e.Kind == KindTool {
		v["args"] = e.Args
	}
	return v
}

// Opened is the answer to an open: the instructions, and each item.
type Opened struct {
	Instructions string
	Tools        []Item
}

// OpenedOf reads the answer to an open, and says what is wrong with it.
// Anything else an item holds is dropped.
func OpenedOf(answer any) (Opened, error) {
	given, _ := answer.(map[string]any)
	instructions, isText := given["instructions"].(string)
	list, isList := given["tools"].([]any)
	if (!isText && given["instructions"] != nil) || !isList {
		return Opened{}, fmt.Errorf("an open is answered { instructions, tools }: a text and a list")
	}
	o := Opened{Instructions: instructions}
	seen := map[string]bool{}
	for i, item := range list {
		e, err := ItemOf(item)
		if err != nil {
			return Opened{}, fmt.Errorf("tools[%d].%w", i, err)
		}
		if seen[e.Name] {
			return Opened{}, fmt.Errorf("tools[%d].name: two items are named %q", i, e.Name)
		}
		seen[e.Name] = true
		o.Tools = append(o.Tools, e)
	}
	return o, nil
}

// Value gives the answer to an open as a run ends with it.
func (o Opened) Value() map[string]any {
	tools := []any{}
	for _, e := range o.Tools {
		tools = append(tools, e.Value())
	}
	return map[string]any{"instructions": o.Instructions, "tools": tools}
}

// Answer is the answer to a call or a resume: a result, which ends the
// call, or working or requests for input, with the state a resume gives
// back.
type Answer struct {
	Ended    bool
	Result   any
	Working  any
	Requests any
	State    any
}

// AnswerOf reads the answer to a call or a resume, or gives false for one
// that holds no result and no state with working or requests.
func AnswerOf(answer any) (Answer, bool) {
	given, _ := answer.(map[string]any)
	if result, ended := given["result"]; ended {
		return Answer{Ended: true, Result: result}, true
	}
	state, kept := given["state"]
	working, works := given["working"]
	requests, asks := given["requests"]
	if !kept || !works && !asks {
		return Answer{}, false
	}
	return Answer{State: state, Working: working, Requests: requests}, true
}
