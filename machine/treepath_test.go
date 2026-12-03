package machine

import "testing"

// A tree holds no file whose path another file system takes for a file of
// .git or of the config directory, and holds the names a directory has.
func TestTreePathRefusesNamesAnotherFileSystemTakesForAnother(t *testing.T) {
	for _, bad := range []string{".git/config", ".GIT/config", "sub/.Git/hooks/x", ".corbie/key", ".CORBIE/key", ".git./config", ".git /config",
		"GIT~1/config", "corbie~1/key", ".git::$INDEX_ALLOCATION/config", ".g\u200cit/config", "a:b", "notes.", "a/../b", "/a.yaml", `a\b`, ""} {
		if TreePath(bad) == nil {
			t.Errorf("the path %q is taken", bad)
		}
	}
	for _, good := range []string{"m.yaml", "sub/notes.md", ".github/workflows/test.yaml", ".gitignore", "notes~", "a b/c.txt", "file.~1~", "v1~beta", "été.md"} {
		if err := TreePath(good); err != nil {
			t.Errorf("the path %q is refused: %v", good, err)
		}
	}
}
