// Package manual is the plugin that gives a script the pages of the manual
// the binary carries.
package manual

import "github.com/zummed/corbie/plugin"

func init() {
	plugin.Register(&plugin.Module{Name: "manual", Page: page, Calls: map[string]*plugin.Call{
		"pages": {Do: list},
		"page":  {Do: one},
	}})
}

// list gives each page's name, group and summary, in the manual's order.
func list(job *plugin.Job, first any, opt plugin.Options) (any, error) {
	if first != nil {
		return nil, plugin.Errorf(plugin.BadInput, "manual.pages takes nothing")
	}
	all, err := carried()
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, p := range all {
		out = append(out, plugin.NewOrdered().Set("name", p.Name).Set("group", p.Group).Set("summary", p.Summary))
	}
	return out, nil
}

// one gives the text of the page of a name.
func one(job *plugin.Job, first any, opt plugin.Options) (any, error) {
	name, err := plugin.Text(first, "the page's name")
	if err != nil {
		return nil, err
	}
	all, err := carried()
	if err != nil {
		return nil, err
	}
	for _, p := range all {
		if p.Name == name {
			return p.Text, nil
		}
	}
	return nil, plugin.Errorf(plugin.NotFound, "the manual has no page %q: manual.pages lists them", name)
}

// carried gives the pages the binary carries.
func carried() ([]plugin.ManualPage, error) {
	if plugin.Manual == nil {
		return nil, plugin.Errorf(plugin.Failed, "this binary carries no manual")
	}
	return plugin.Manual(), nil
}

const page = `manual: this plugin gives a script the pages of the manual the binary carries.

  manual.pages()      returns each page as { name, group, summary }, in the manual's order
  manual.page(name)   returns the text of one page

name is a page's name, such as "flow" or "corbie run submit".

- The pages are those of the runner's own binary, so they match the Corbie
  that runs the script.
- A pack's pages are files of a project, and are not among them.

Errors:
  not_found   the manual has no page of that name
  bad_input   pages was given something, or name is not text

Needs nothing.

This script gives an agent's tool a page, or the list of pages.

    manual.page("flow").startsWith("Flow: a flow runs each stage once")   // gives true
    manual.pages().some((p) => p.name === "statechart")                   // gives true
    manual.pages()[0]
    // gives { name: "corbie", group: "Start", summary: "Corbie: an orchestrator for scripts and AI agents." }
`
