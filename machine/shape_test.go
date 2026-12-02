package machine

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"strings"
	"testing"
	"time"
)

// astray is a machine type whose reader and whose shape do not agree, in
// each of the three ways they can fail to.
type astray struct{ probe }

func (astray) Name() string { return "astray" }

func (astray) Shape() *Shape {
	return &Shape{Name: "astray", What: "a machine gone astray", Fields: []Field{
		{Name: "count", Kind: KindNumber, Description: "a number, which the reader reads as text"},
		{Name: "unread", Kind: KindWord, Description: "a field the reader never asks for"},
	}}
}

func (astray) Fill(p *Parser, f *Fields) any {
	f.Text("count")
	f.Text("unnamed")
	f.Of("count")
	return &probeBody{}
}

func (astray) Check(*Checker, *Definition) {}
func (astray) Show(jsontext.Value) Shown   { return Shown{} }

func init() { Register(astray{}) }

// A definition is read by its type's shape and by nothing else: a reader
// that reads a field the shape does not name, reads one as another kind
// than the shape gives it, or leaves one the shape names unread, is a
// fault of Corbie's that the first definition read brings out.
func Test_machine_reader_reads_exactly_what_its_shape_names(t *testing.T) {
	got := problems(t, "astray: a\n", nil)
	for _, want := range []string{
		`unnamed: Corbie reads a field "unnamed" here that its own account of a machine gone astray does not name`,
		`count: Corbie reads the field "count" here as another kind of value`,
		`names a field "unread" that it does not read`,
		`count: Corbie reads mappings in the field "count" here, and its own account of a machine gone astray gives them no shape`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the fault is not said: %q in\n%s", want, got)
		}
	}
	// One whose reader and shape agree is read, and says nothing of either.
	if _, err := Parse([]byte("probe: p\nvalue: 1\nwork:\n  a: { script: ./a.js, timeout: 5s }\n"), files(map[string]string{"a.js": ""})); err != nil {
		t.Fatal(err)
	}
}

// What a definition of a type may hold is given whole: its type and name
// field and what every type takes, the type's own, and each mapping's shape
// once, by its name, so that a shape that holds itself is still finite.
func Test_machine_a_type_is_described_by_what_its_reader_reads(t *testing.T) {
	d, ok := Describe("probe")
	if !ok {
		t.Fatal("the probe is not described")
	}
	var names []string
	for _, shape := range []string{"definition", "probe"} {
		for _, f := range d.Shapes[shape].Fields {
			names = append(names, f.Name)
		}
	}
	if got := strings.Join(names, " "); got != "probe description input keep limits allow deny approve hooks title meta lifetime update receive read work value" {
		t.Errorf("a probe's definition holds: %s", got)
	}
	if d.Shapes["job"] != JobShape || d.Shapes["address"] != AddressShape || d.Shapes["limits"] == nil || len(d.Shapes) != 8 {
		t.Errorf("its shapes are %v", d.Shapes)
	}
	if _, ok := Describe("nothing"); ok {
		t.Error("a type that is not there was described")
	}
}

// A shape may lead back to itself.
func TestShapeMayLeadBackToItself(t *testing.T) {
	const tree = `{"type":"object","properties":{"child":{"anyOf":[{"type":"null"},{"$ref":"#"}]}}}`
	for _, text := range []string{
		`{"type":"object","properties":{"child":{"$ref":"#"}}}`,
		tree,
		`{"type":"object","properties":{"left":{"$ref":"#"},"right":{"$ref":"#"}}}`,
		`{"type":"object","properties":{"kids":{"type":"array","items":{"$ref":"#"}}}}`,
		`{"type":"object","additionalProperties":{"$ref":"#"}}`,
		`{"type":"object","properties":{"a":{"$ref":"#"}},"additionalProperties":{"$ref":"#"}}`,
		`{"type":"object","properties":{"a":{"$ref":"#"}},"patternProperties":{"^b":{"$ref":"#"}}}`,
		`{"type":"object","properties":{"list":{"prefixItems":[{"$ref":"#"}],"items":{"$ref":"#"}}}}`,
		// Two branches that lead back by different names.
		`{"type":"object","anyOf":[{"properties":{"and":{"type":"array","items":{"$ref":"#"}}}},{"properties":{"or":{"type":"array","items":{"$ref":"#"}}}}]}`,
		// One value goes down the then or the else.
		`{"type":"object","if":{"properties":{"kind":{"const":"a"}}},"then":{"properties":{"c":{"$ref":"#"}}},"else":{"properties":{"c":{"$ref":"#"}}}}`,
		// Two parts that go down one value and never meet: each level is
		// checked twice, and no more.
		`{"type":"object","allOf":[{"$ref":"#/$defs/a"},{"$ref":"#/$defs/b"}],"$defs":{"a":{"properties":{"c":{"$ref":"#/$defs/a"}}},"b":{"properties":{"c":{"$ref":"#/$defs/b"}}}}}`,
		`{"type":"object","allOf":[{"$ref":"#/$defs/a"},{"$ref":"#/$defs/a"}],"$defs":{"a":{"properties":{"c":{"$ref":"#/$defs/a"}}}}}`,
	} {
		var shape map[string]any
		if err := json.Unmarshal([]byte(text), &shape); err != nil {
			t.Fatal(err)
		}
		if _, err := CompileShape(shape); err != nil {
			t.Errorf("%s: %v", text, err)
		}
	}
	var shape map[string]any
	if err := json.Unmarshal([]byte(tree), &shape); err != nil {
		t.Fatal(err)
	}
	schema, err := CompileShape(shape)
	if err != nil {
		t.Fatal(err)
	}
	chain := func(depth int, leaf any) any {
		for range depth {
			leaf = map[string]any{"child": leaf}
		}
		return leaf
	}
	if err := Fits(schema, chain(3, nil)); err != nil {
		t.Errorf("a chain ending in null: %v", err)
	}
	if err := Fits(schema, chain(3, 1.0)); err == nil || !strings.Contains(err.Error(), "at /child/child/child: ") {
		t.Errorf("a chain ending in a number: %v", err)
	}
}

// A value wrong at many places says each one, in time that grows with how
// many there are.
func TestAValueWrongAtManyPlacesIsSaidQuickly(t *testing.T) {
	schema, err := CompileShape(map[string]any{"type": "object", "properties": map[string]any{"list": map[string]any{"type": "array", "items": map[string]any{"type": "number"}}}})
	if err != nil {
		t.Fatal(err)
	}
	list := make([]any, 100000)
	for i := range list {
		list[i] = "text"
	}
	began := time.Now()
	err = Fits(schema, map[string]any{"list": list})
	if err == nil || !strings.Contains(err.Error(), "at /list/99999: ") {
		t.Fatalf("%.300v", err)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("it took %s", took)
	}
}

// A value of the wrong type is said in the short form's words: a list and a
// map.
func TestAWrongTypeIsSaidAsTheShortFormNamesIt(t *testing.T) {
	full, err := ShortForm{}.Full(map[string]any{"l": "list", "m": "map"})
	if err != nil {
		t.Fatal(err)
	}
	schema, err := CompileShape(full)
	if err != nil {
		t.Fatal(err)
	}
	err = Fits(schema, map[string]any{"l": map[string]any{}, "m": []any{}})
	if want := "at /l: got map, want list; at /m: got list, want map"; err == nil || err.Error() != want {
		t.Errorf("got %v, want %s", err, want)
	}
}
