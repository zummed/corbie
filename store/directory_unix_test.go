//go:build unix

package store

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func Test_store_directory_list_when_read_only(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write anywhere")
	}
	for _, withLocks := range []bool{false, true} {
		s, dir := newDirectory(t)
		must[bool](t)(s.Write(ctx, "r/a", strings.NewReader("x"), OnlyIfNew))
		if withLocks {
			must[bool](t)(s.Write(ctx, "r/b", strings.NewReader("x"), Overwrite))
			if _, err := s.Delete(ctx, "r/b", Overwrite); err != nil {
				t.Fatal(err)
			}
		}
		var dirs []string
		if err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if d.IsDir() {
				dirs = append(dirs, path)
			} else {
				if err := os.Chmod(path, 0o400); err != nil {
					t.Error(err)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		for _, d := range dirs {
			if err := os.Chmod(d, 0o500); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() {
			for _, d := range dirs {
				if err := os.Chmod(d, 0o700); err != nil {
					t.Error(err)
				}
			}
		})
		names, err := Names(s.List(ctx, "r", 0))
		if err != nil || !slices.Equal(names, []string{"r/a"}) {
			t.Fatalf("listing a directory that can only be read: %v %v", names, err)
		}
		if v, _ := read(t, s, "r/a"); v != "x" {
			t.Fatal("reading a directory that can only be read")
		}
	}
}

// A directory store this user may not read is reported as that, and not as
// a directory that holds no store.
func TestCheckSaysADirectoryItMayNotRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	dir := t.TempDir()
	s, err := Open(dir, Proof{})
	if err != nil {
		t.Fatal(err)
	}
	if err := SetUp(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, VersionName), 0); err != nil {
		t.Fatal(err)
	}
	err = Check(context.Background(), s)
	if err == nil || !strings.Contains(err.Error(), "permission denied") || strings.Contains(err.Error(), "not a Corbie store") {
		t.Fatalf("a version this user may not read gave: %v", err)
	}
}
