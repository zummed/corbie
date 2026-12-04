package controller

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/controller/internal/delivery"
	"github.com/zummed/corbie/identity"
	"github.com/zummed/corbie/run"
	"github.com/zummed/corbie/store"
)

// Test_store_shapes_name_their_version compares the JSON fields of what is
// stored, and the store's paths, with the golden file of store.Version.
func Test_store_shapes_name_their_version(t *testing.T) {
	got := store.Shapes(run.Head{}, run.Step{}, run.Message{}, run.Job{}, run.Receipt{},
		run.Emitted{}, run.CallResult{}, identity.Value{}, identity.Trust{}, blob.Ref{},
		treeEntry{}, carriedNote{}, triedNote{}, delivery.Location{}) + "\n" + paths()
	compareShapes(t, fmt.Sprintf("shapes-v%d.golden", store.Version), got)
}

// compareShapes compares shapes with a golden file under testdata, and
// writes the file where there is none and CORBIE_UPDATE is set.
func compareShapes(t *testing.T, name, got string) {
	t.Helper()
	golden := filepath.Join("testdata", name)
	want, err := os.ReadFile(golden)
	if errors.Is(err, fs.ErrNotExist) && os.Getenv("CORBIE_UPDATE") != "" {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err != nil {
		t.Fatalf("read %s: %v: raise store.Version, delete the golden file of the old one, and run the test with CORBIE_UPDATE=1", golden, err)
	}
	if string(want) != got {
		t.Fatalf("the stored shapes changed: raise store.Version, or, when it was raised since the last release, delete %s; then run the test with CORBIE_UPDATE=1\n\nwant:\n%s\ngot:\n%s", golden, want, got)
	}
}

// paths gives the path of each kind of value in the store, with fixed names.
func paths() string {
	return strings.Join([]string{
		store.VersionName,
		store.Message("party", "sender", "message"),
		store.RunningHead("ctl", "client/run"),
		store.FinishedHead("ctl", "client/run"),
		store.Steps("ctl", "client/run"),
		store.Emits("ctl", "client/run"),
		store.Carried("ctl", "client/run"),
		store.Tried("ctl", "client/run"),
		store.Blob("ctl", "client/run", "name"),
		store.Wake("ctl", time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), "client/run", "what"),
		store.Trust("ctl", "party"),
		store.TakenList("runner"),
		store.Upload("ctl", "client", "message", "name"),
		store.Receipt("ctl", "sender", "message"),
		store.Result("ctl", "sender", "message"),
		store.ReceiptBlob("ctl", "sender", "message", "name"),
		store.Tree("ctl", "/home"),
		store.LocationFile("ctl", "/home/boiler"),
		store.LocationBlob("ctl", "/home/boiler", "name"),
		store.SourceBlob("ctl", "/home", "name"),
		store.Key("ctl", "/home/boiler", "kitchen"),
		store.Secret("ctl", "/home", "name"),
		store.Value("ctl", "/home", "name"),
	}, "\n") + "\n"
}
