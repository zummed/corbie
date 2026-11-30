package gateway_test

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/zummed/corbie/client"
)

// The gateway gives a tree's files to the tree's client: each file the
// submit sent, a file no machine names among them, with the tree's version.
// A submit that names another version is refused, and one that names the
// tree's version is taken. The package asks the same route.
func Test_client_gateway_gives_a_trees_files(t *testing.T) {
	s := newSeveral(t)
	editor, viewer := s.enrol("editor", "all", "at:/**"), s.enrol("viewer", "at:/elsewhere")
	as := s.serve(editor, map[string]*client.Client{"edits": editor, "views": viewer})
	edits, views := as("edits"), as("views")
	files := map[string]string{
		"greet.yaml": "flow: greet\nstages:\n  say: { job: { script: ./greet.js } }\n",
		"greet.js":   `return "hello"`,
		"README":     "what it is for\n",
		"logo.bin":   "\xff\xfe\x00",
	}
	status, answer, text := edits.tree(`{"at": "/house"}`, files)
	version, _ := answer["tree"].(map[string]any)["version"].(string)
	if status != 200 || answer["taken"] != true || len(version) != 64 {
		t.Fatalf("the submit was answered %d %s", status, text)
	}
	status, answer, text = edits.do("GET", "/trees?at=/house", "")
	given, _ := answer["files"].(map[string]any)
	if status != 200 || answer["version"] != version || len(given) != 4 {
		t.Fatalf("the export was answered %d %s", status, text)
	}
	for _, name := range []string{"greet.yaml", "greet.js", "README"} {
		if file, _ := given[name].(map[string]any); file["text"] != files[name] {
			t.Errorf("the export gave %s as %v", name, given[name])
		}
	}
	if file, _ := given["logo.bin"].(map[string]any); file["base64"] != base64.StdEncoding.EncodeToString([]byte(files["logo.bin"])) {
		t.Errorf("the export gave logo.bin as %v", given["logo.bin"])
	}
	// Another client is refused, and a prefix with no tree.
	if status, _, text := views.do("GET", "/trees?at=/house", ""); status != 403 || !strings.Contains(text, "the tree /house belongs to the client editor") {
		t.Errorf("the viewer's export was answered %d %s", status, text)
	}
	if status, _, text := edits.do("GET", "/trees?at=/nowhere", ""); status != 403 || !strings.Contains(text, "no tree is recorded at /nowhere") {
		t.Errorf("an export of no tree was answered %d %s", status, text)
	}
	if status, _, text := edits.do("GET", "/trees?at=/house&life=1m", ""); status != 400 {
		t.Errorf("an export with another parameter was answered %d %s", status, text)
	}
	// A submit from another version is refused, and the tree is as it was.
	files["README"] = "changed\n"
	if status, answer, text := edits.tree(`{"at": "/house", "from": "`+strings.Repeat("0", 64)+`"}`, files); status != 200 || answer["taken"] != false || !strings.Contains(text, "is at version "+version) {
		t.Errorf("the submit from another version was answered %d %s", status, text)
	}
	if status, answer, text := edits.tree(`{"at": "/house", "from": "`+version+`"}`, files); status != 200 || answer["taken"] != true {
		t.Errorf("the submit from the tree's version was answered %d %s", status, text)
	}
	// The package asks the gateway for the files.
	tree, err := client.Remote(edits.url, "edits").Export(context.Background(), "/house", "", 0, 0)
	if err != nil || tree.Version == version || string(tree.Files["README"]) != "changed\n" || string(tree.Files["logo.bin"]) != files["logo.bin"] {
		t.Errorf("the package's export gave %+v: %v", tree, err)
	}
	if _, err := client.Remote(views.url, "views").Export(context.Background(), "/house", "", 0, 0); err == nil || !strings.Contains(err.Error(), "belongs to the client editor") {
		t.Errorf("the viewer's export through the package gave %v", err)
	}
}
