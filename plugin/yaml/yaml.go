// Package yaml is the plugin for reading a YAML document as data, and
// writing data as YAML.
package yaml

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/zummed/corbie/plugin"
)

func init() {
	plugin.Register(&plugin.Module{Name: "yaml", Page: page, Calls: map[string]*plugin.Call{
		"parse": {Do: parse},
		"write": {Do: write},
	}})
}

func parse(job *plugin.Job, first any, opt plugin.Options) (any, error) {
	data, _, err := job.Contents(first)
	if err != nil {
		return nil, err
	}
	return Data(data)
}

// Data reads one YAML document into plain data: maps, with their keys in
// the order written, lists, text, numbers, true or false, and null.
func Data(data []byte) (any, error) {
	d := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := d.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return nil, plugin.Errorf(plugin.BadInput, "the document cannot be read: %s", strings.TrimPrefix(err.Error(), "yaml: "))
	}
	var more yaml.Node
	if err := d.Decode(&more); !errors.Is(err, io.EOF) {
		return nil, plugin.Errorf(plugin.BadInput, "the document cannot be read: it holds more than one document")
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return nil, nil
	}
	budget := 200000
	return plain(doc.Content[0], &budget, map[*yaml.Node]bool{})
}

// plain turns a node into plain data. Aliases may not grow a document far
// beyond what was written, nor contain themselves.
func plain(n *yaml.Node, budget *int, inside map[*yaml.Node]bool) (any, error) {
	bad := func(at *yaml.Node, why string) (any, error) {
		return nil, plugin.Errorf(plugin.BadInput, "the document cannot be read: line %d: %s", at.Line, why)
	}
	if *budget--; *budget < 0 {
		return bad(n, "its aliases make it far larger than what is written")
	}
	switch n.Kind {
	case yaml.AliasNode:
		if inside[n.Alias] {
			return bad(n, "an alias contains itself")
		}
		inside[n.Alias] = true
		defer delete(inside, n.Alias)
		return plain(n.Alias, budget, inside)
	case yaml.MappingNode:
		m := plugin.NewOrdered()
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yaml.ScalarNode {
				return bad(k, "a key is plain text, a number or true or false")
			}
			if _, dup := m.Values[k.Value]; dup {
				return bad(k, fmt.Sprintf("the key %q is written twice", k.Value))
			}
			v, err := plain(n.Content[i+1], budget, inside)
			if err != nil {
				return nil, err
			}
			m.Set(k.Value, v)
		}
		return m, nil
	case yaml.SequenceNode:
		list := make([]any, 0, len(n.Content))
		for _, item := range n.Content {
			v, err := plain(item, budget, inside)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		return list, nil
	case yaml.ScalarNode:
		// A plain value YAML would read as a date stays the text written.
		fits := true
		switch n.ShortTag() {
		case "!!null":
			if fits = slices.Contains([]string{"", "~", "null", "Null", "NULL"}, n.Value); fits {
				return nil, nil
			}
		case "!!bool":
			var b bool
			if fits = n.Decode(&b) == nil; fits {
				return b, nil
			}
		case "!!int", "!!float":
			var f float64
			if fits = n.Decode(&f) == nil; fits {
				return f, nil
			}
		}
		if !fits {
			return bad(n, fmt.Sprintf("the tag %s does not fit the value %q", n.ShortTag(), n.Value))
		}
		return n.Value, nil
	}
	return bad(n, "this part cannot be read")
}

func write(job *plugin.Job, first any, opt plugin.Options) (any, error) {
	doc, err := node(first)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, plugin.Errorf(plugin.BadInput, "this cannot be written as YAML: %v", err)
	}
	if err := enc.Close(); err != nil {
		return nil, plugin.Errorf(plugin.BadInput, "this cannot be written as YAML: %v", err)
	}
	return out.String(), nil
}

// node gives data as the part of a document that writes it, a map's keys in
// their order. It refuses anything that is not plain data: a handle to a
// secret, a blob or bytes anywhere in it.
func node(v any) (*yaml.Node, error) {
	n := &yaml.Node{}
	switch v := v.(type) {
	case nil, bool, float64, string:
		return n, n.Encode(v)
	case *plugin.Ordered:
		n.Kind = yaml.MappingNode
		for k, item := range v.All() {
			key, _ := node(k)
			value, err := node(item)
			if err != nil {
				return nil, err
			}
			n.Content = append(n.Content, key, value)
		}
		return n, nil
	case []any:
		n.Kind = yaml.SequenceNode
		for _, item := range v {
			value, err := node(item)
			if err != nil {
				return nil, err
			}
			n.Content = append(n.Content, value)
		}
		return n, nil
	case *plugin.Secret:
		return nil, plugin.Errorf(plugin.BadInput, "a secret cannot be written as YAML: it can go only where a plugin's page says a secret may")
	}
	return nil, plugin.Errorf(plugin.BadInput, "only plain data can be written as YAML: text, numbers, true or false, null, lists and maps, and not %s", plugin.KindOf(v))
}

const page = `yaml: this plugin parses a YAML document into data and writes data as YAML.

  yaml.parse(document)    returns the document's data
  yaml.write(data)        returns the data as a YAML document

document is text, bytes or a blob, and holds one YAML document.

- parse gives maps, lists, text, numbers, true or false, and null. A map's
  keys are in the order the document writes them.
- A value YAML would read as a date or a time stays the text written.
- A tag other than !!str, !!int, !!float, !!bool and !!null is ignored. One
  of these that does not fit its value is refused: "!!int abc".
- An alias gives a copy of the value its anchor names. A merge key, <<, is an
  ordinary key.
- A number with a leading 0 is octal, and a _ in a number is dropped: 010
  gives 8 and 1_000 gives 1000. A code such as a postcode is quoted: "01234".
- write writes a map's keys in the order the script wrote them, with an
  indent of two spaces, and puts text in quotes where it would otherwise read
  as another value.

Errors:
  bad_input   the document is not YAML, it holds more than one document, it
              starts with a %YAML directive other than 1.1, or a key is a map,
              a list or written twice, or a tag does not fit its value (the
              message gives the line); or
              write was given something that is not plain data

Needs nothing.

This script reads a document and writes another.

    const toolkit = yaml.parse("description: The weather.\ntools:\n  forecast: { args: {} }\n")
    toolkit.description          // gives "The weather."
    Object.keys(toolkit.tools)   // gives ["forecast"]

    yaml.write({ name: "tea", sizes: [1, 2], hot: "true" })
    // gives "name: tea\nsizes:\n  - 1\n  - 2\nhot: \"true\"\n"
`
