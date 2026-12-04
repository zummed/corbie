package delivery

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/zummed/corbie/store"
)

// Test_store_key_file_shape_names_its_version compares the JSON fields of a
// key's file with the golden file of store.Version. Set CORBIE_UPDATE to
// write the file where there is none.
func Test_store_key_file_shape_names_its_version(t *testing.T) {
	got := store.Shapes(keyFile{})
	golden := filepath.Join("testdata", fmt.Sprintf("key-file-v%d.golden", store.Version))
	want, err := os.ReadFile(golden)
	if errors.Is(err, fs.ErrNotExist) && os.Getenv("CORBIE_UPDATE") != "" {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err != nil || string(want) != got {
		t.Fatalf("the shape of a key's file changed: raise store.Version, or, when it was raised since the last release, delete %s; then run the test with CORBIE_UPDATE=1 (%v)\n\nwant:\n%s\ngot:\n%s", golden, err, want, got)
	}
}
