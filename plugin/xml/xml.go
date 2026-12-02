// Package xml is the plugin for reading a document as a tree, and writing
// a tree as a document.
package xml

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html/charset"

	"github.com/zummed/corbie/plugin"
)

func init() {
	plugin.Register(&plugin.Module{Name: "xml", Page: page, Calls: map[string]*plugin.Call{
		"parse": {Do: parse},
		"write": {Options: []string{"indent"}, Do: write},
	}})
}

// An open element is one whose end has not been read yet.
type open struct {
	tag      string
	attrs    *plugin.Ordered
	text     strings.Builder
	children []any
}

// name gives a name as it was written, prefix and all.
func name(n xml.Name) string {
	if n.Space != "" {
		return n.Space + ":" + n.Local
	}
	return n.Local
}

func parse(job *plugin.Job, first any, opt plugin.Options) (any, error) {
	data, _, err := job.Contents(first)
	if err != nil {
		return nil, err
	}
	d := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\uFEFF"))))
	d.CharsetReader = charset.NewReaderLabel
	if _, isText := first.(string); isText {
		// Text is read as it is, whatever its first line says it was
		// written in.
		d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	}
	bad := func(why string) (any, error) {
		line, _ := d.InputPos()
		return nil, plugin.Errorf(plugin.BadInput, "the document cannot be read: line %d: %s", line, why)
	}
	var stack []*open
	var top map[string]any
	for atStart := true; ; atStart = false {
		// Names are taken as written, so what closes what is checked here,
		// and so is what else a document may not have.
		token, err := d.RawToken()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, plugin.Errorf(plugin.BadInput, "the document cannot be read: %v", err)
		}
		switch token := token.(type) {
		case xml.StartElement:
			if top != nil {
				return bad("<" + name(token.Name) + "> starts a second top element, and a document has one")
			}
			attrs := plugin.NewOrdered()
			for _, a := range token.Attr {
				if _, twice := attrs.Values[name(a.Name)]; twice {
					return bad("<" + name(token.Name) + "> has the attribute " + name(a.Name) + " twice")
				}
				attrs.Set(name(a.Name), a.Value)
			}
			stack = append(stack, &open{tag: name(token.Name), attrs: attrs, children: []any{}})
		case xml.EndElement:
			if len(stack) == 0 {
				return bad("</" + name(token.Name) + "> closes nothing")
			}
			done := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if done.tag != name(token.Name) {
				return bad("</" + name(token.Name) + "> closes <" + done.tag + ">")
			}
			node := map[string]any{"tag": done.tag, "attrs": done.attrs, "text": done.text.String(), "children": done.children}
			if len(stack) == 0 {
				top = node
				continue
			}
			parent := stack[len(stack)-1]
			parent.children = append(parent.children, node)
			parent.text.WriteString(done.text.String())
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text.Write(token)
			} else if len(bytes.Trim(token, " \t\r\n")) > 0 {
				return bad("there is text outside the top element")
			}
		case xml.ProcInst:
			if token.Target == "xml" && !atStart {
				return bad("the XML declaration is not at the start of the document")
			}
		}
	}
	if len(stack) > 0 {
		return bad("<" + stack[len(stack)-1].tag + "> is not closed")
	}
	if top == nil {
		return bad("it has no element")
	}
	return top, nil
}

func write(job *plugin.Job, first any, opt plugin.Options) (any, error) {
	indent, err := opt.Int("indent", 0)
	if err != nil {
		return nil, err
	}
	if indent < 0 {
		return nil, plugin.Errorf(plugin.BadInput, "the option \"indent\" is 0 or more, and is %d", indent)
	}
	var out bytes.Buffer
	enc := xml.NewEncoder(&out)
	if indent > 0 {
		enc.Indent("", strings.Repeat(" ", indent))
	}
	if err := element(enc, first); err != nil {
		return nil, err
	}
	if err := enc.Flush(); err != nil {
		return nil, plugin.Errorf(plugin.BadInput, "the document cannot be written: %v", err)
	}
	return out.String(), nil
}

// fields are the fields of an element.
var fields = []string{"tag", "attrs", "text", "children"}

// element writes an element and what is inside it: its children, or, when
// it has none, its text.
func element(enc *xml.Encoder, v any) error {
	node, ok := v.(*plugin.Ordered)
	if !ok {
		return plugin.Errorf(plugin.BadInput, "an element is { tag, attrs, text, children }, and this is %s", plugin.KindOf(v))
	}
	tag, _ := node.Get("tag").(string)
	if !isName(tag) {
		return plugin.Errorf(plugin.BadInput, "an element is { tag, attrs, text, children }, and its tag a name an element can have, not %q", tag)
	}
	for field := range node.All() {
		if !slices.Contains(fields, field) {
			return plugin.Errorf(plugin.BadInput, "<%s>: an element is { tag, attrs, text, children }, and has no field %q", tag, field)
		}
	}
	attrs, isMap := node.Get("attrs").(*plugin.Ordered)
	if !isMap && node.Get("attrs") != nil {
		return plugin.Errorf(plugin.BadInput, "<%s>: attrs is a map, and this is %s", tag, plugin.KindOf(node.Get("attrs")))
	}
	children, isList := node.Get("children").([]any)
	if !isList && node.Get("children") != nil {
		return plugin.Errorf(plugin.BadInput, "<%s>: children is a list, and this is %s", tag, plugin.KindOf(node.Get("children")))
	}
	start := xml.StartElement{Name: xml.Name{Local: tag}}
	for name, written := range attrs.All() {
		value, err := textOf(written)
		if err != nil || !isName(name) {
			return plugin.Errorf(plugin.BadInput, "<%s>: an attribute has a name an attribute can have, not %q, and its value is text, a number or true or false", tag, name)
		}
		start.Attr = append(start.Attr, xml.Attr{Name: xml.Name{Local: name}, Value: value})
	}
	if err := enc.EncodeToken(start); err != nil {
		return err
	}
	if len(children) == 0 {
		text, err := textOf(node.Get("text"))
		if err != nil {
			return plugin.Errorf(plugin.BadInput, "<%s>: an element's text is text, a number or true or false", tag)
		}
		if err := enc.EncodeToken(xml.CharData(text)); err != nil {
			return err
		}
	}
	for _, child := range children {
		if err := element(enc, child); err != nil {
			return err
		}
	}
	return enc.EncodeToken(start.End())
}

// isName says whether parse reads a name as it is, so that a name taken
// from data writes no markup of its own and reads back the same.
func isName(n string) bool {
	token, err := xml.NewDecoder(strings.NewReader("<" + n + "/>")).RawToken()
	start, isStart := token.(xml.StartElement)
	return err == nil && isStart && name(start.Name) == n
}

func textOf(v any) (string, error) {
	switch v := v.(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	case float64:
		// v + 0 writes -0 as 0, as a script writes it as text.
		return strconv.FormatFloat(v+0, 'f', -1, 64), nil
	case bool:
		return strconv.FormatBool(v), nil
	}
	return "", plugin.Errorf(plugin.BadInput, "this should be text, a number or true or false, and is %s", plugin.KindOf(v))
}

const page = `xml: this plugin parses an XML document into a tree of elements and writes a tree as XML.

  xml.parse(document)               returns the document's top element
  xml.write(element, { indent })    returns the element and all inside it as text

document is text, bytes or a blob. Text is read as it is. Bytes and a blob are
decoded from the character set that their XML declaration names, such as
ISO-8859-1; a document in UTF-16 is refused.

Options:
  indent   spaces of indent for each level; default 0, which writes one line

An element is plain data with these fields.

  tag        its name as written, with any prefix ("dc:creator")
  attrs      a map of its attributes; a namespace declaration ("xmlns:dc") is an attribute
  text       all the text inside it, its children's included, with entities decoded
  children   the elements directly inside it

- parse leaves comments out. It decodes the five entities of XML, such as
  &amp;, and character references, such as &#160;, and refuses any other
  entity, &nbsp; and one a DOCTYPE declares included.
- write takes the same fields, and attrs, text and children may be omitted.
  It refuses any other field.
- write writes an element's children, or its text when it has none, so
  '<p>a <b>b</b></p>' parsed and written gives '<p><b>b</b></p>'.
- write escapes text and attribute values, each of which is text, a number,
  true or false. It writes a character XML cannot hold as U+FFFD, and null
  as empty text.
- parse gives attrs in the order the document writes them, and write writes
  them in the order of the map.

Errors:
  bad_input   the document is not well formed (the message gives the line), or
              a tag or an attribute has a name that XML does not allow, or
              an element to write has a field or a value that is not as above

Needs nothing.

This script parses a document and writes another.

    const feed = xml.parse('<feed lang="en"><entry><title>One</title></entry></feed>')
    feed.attrs.lang                       // gives "en"
    feed.children[0].children[0].text     // gives "One"

    xml.write({ tag: "order", attrs: { id: 7 }, children: [{ tag: "item", text: "tea & cake" }] })
    // gives '<order id="7"><item>tea &amp; cake</item></order>'
`
