//go:build !windows

package permission

import (
	"github.com/zummed/corbie/store"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func set(layers ...Layer) *Set { return &Set{Layers: layers, Scratch: "/scratch/job"} }

func TestScopes(t *testing.T) {
	for _, c := range []struct {
		entry, kind, value string
		want               bool
	}{
		{"fs.read:/srv/reports/**", Read, "/srv/reports/2026/a.md", true},
		{"fs.read:/srv/reports/**", Read, "/srv/reports", true},
		{"fs.read:/srv/reports/**", Read, "/srv/other/a", false},
		{"fs.read:/srv/reports/**", Write, "/srv/reports/a", false},
		{"fs.read:/srv/*/a.md", Read, "/srv/x/a.md", true},
		{"fs.read:/srv/*/a.md", Read, "/srv/x/y/a.md", false},
		{"fs.read:/srv/*.md", Read, "/srv/notes.md", true},
		{"fs.read:/srv/**/a.md", Read, "/srv/x/y/a.md", true},
		{"fs.read:/**", Read, "/srv/x/a.md", true},
		{"fs.read:/*", Read, "/srv", true},
		{"fs.read:/*", Read, "/srv/a", false},
		{"fs.write:out/**", Write, "/scratch/job/out/a", true},
		{"fs.write:out/**", Write, "/out/a", false},
		{"net:api.github.com", Net, "api.github.com:443", true},
		{"net:api.github.com", Net, "api.github.com:22", true},
		{"net:api.github.com:443", Net, "api.github.com:22", false},
		{"net:*.github.com", Net, "api.github.com:443", true},
		{"net:*.github.com", Net, "a.b.github.com:443", false},
		{"net:*.github.com", Net, "github.com:443", false},
		{"net:10.0.0.5", Net, "10.0.0.5:5432", true},
		{"net:10.0.0.*", Net, "10.0.0.77:1", true},
		{"net:[::1]:8080", Net, "[::1]:8080", true},
		{"exec:git", Exec, "git", true},
		{"env:HOME", Env, "HOME", true},
		{"env:AWS_*", Env, "AWS_REGION", true},
		{"env:HOME", Env, "HOME2", false},
		{"network", Net, "anything.example:1", true},
		{"network", Read, "/x", false},
		{"disk", Write, "/x", true},
		{"all", Secret, "ANY@net:x.example:443", true},
		{"secret:TOKEN@net:api.github.com", Secret, "TOKEN@net:api.github.com:443", true},
		{"secret:TOKEN@net:api.github.com", Secret, "TOKEN@net:evil.example:443", false},
		{"secret:TOKEN@net:api.github.com", Secret, "OTHER@net:api.github.com:443", false},
		{"secret:TOKEN@*", Secret, "TOKEN@exec:deploy", true},
		{"secret:TOKEN@*", Secret, "TOKEN@net.unencrypted:ha.local:8123", true},
		{"secret:TOKEN@net.unencrypted:ha.local:8123", Secret, "TOKEN@net.unencrypted:ha.local:8123", true},
		{"secret:TOKEN@net.unencrypted:ha.local:8123", Secret, "TOKEN@net:ha.local:8123", true},
		{"secret:TOKEN@net.unencrypted:ha.local:8123", Secret, "TOKEN@net.unencrypted:other.local:8123", false},
		{"secret:TOKEN@net:ha.local:8123", Secret, "TOKEN@net.unencrypted:ha.local:8123", false},
		{"secret:TOKEN@net.unencrypted:ha.local", Secret, "TOKEN@exec:ha.local", false},
		{"secret:TOKEN@exec:deploy", Secret, "TOKEN@exec:deploy", true},
		{"secret:TOKEN@fs.write:/etc/app/key", Secret, "TOKEN@fs.write:/etc/app/key", true},
	} {
		if got := set().matches(c.entry, c.kind, c.value); got != c.want {
			t.Errorf("%s against %s:%s is %v, want %v", c.entry, c.kind, c.value, got, c.want)
		}
	}
}

func TestLocationScopes(t *testing.T) {
	home := &Set{Prefix: "/home"}
	for _, c := range []struct {
		entry, kind, value string
		want               bool
	}{
		{"send:thermostats/*", Send, "/home/thermostats/kitchen", true},
		{"send:thermostats/*", Send, "/home/thermostats/a/b", false},
		{"send:thermostats/*", Send, "/work/thermostats/kitchen", false},
		{"send:/work/**", Send, "/work/a/b", true},
		{"send:/work/**", Send, "/workshop/a", false},
		{"send:/work/services/lookup", Send, "/work/services/lookup", true},
		{"send:/work/services/lookup", At, "/work/services/lookup", false},
		{"at:/home", At, "/home", true},
		{"at:/home", At, "/home2", false},
		{"at:/home", At, "/home/a", false},
		{"at:/**", At, "/home", true},
		{"at:/home/**", At, "/home/a/b", true},
		{"all", Send, "/work/a", true},
		{"all", At, "/home", true},
		{"network", Send, "/work/a", false},
		{"disk", Send, "/work/a", false},
		{"exec", At, "/home", false},
		{"env", At, "/home", false},
	} {
		if got := home.matches(c.entry, c.kind, c.value); got != c.want {
			t.Errorf("%s against %s:%s is %v, want %v", c.entry, c.kind, c.value, got, c.want)
		}
	}
	// With no tree, a location with no leading / names nothing.
	if (&Set{}).matches("send:thermostats/*", Send, "/thermostats/kitchen") {
		t.Error("a relative location matched with no tree's prefix")
	}
	if got, err := ReadLocation("/home", "thermostats/*"); err != nil || got != "/home/thermostats/*" {
		t.Errorf("thermostats/* at /home reads as %q (%v)", got, err)
	}
	if got, err := ReadLocation("/home", "/work/a"); err != nil || got != "/work/a" {
		t.Errorf("/work/a at /home reads as %q (%v)", got, err)
	}
	if _, err := ReadLocation("", "thermostats/*"); err == nil {
		t.Error("a relative location was read with no tree's prefix")
	}
}

func Test_permission_where_locations_are_written(t *testing.T) {
	// In a definition: send relative or in full, and at in full, for a job
	// that submits a tree.
	for _, entry := range []string{"send:thermostats/*", "send:/work/**", "send:${input.to}", "send:.work/*", "at:/home", "at:/**"} {
		if err := CheckWritten(entry); err != nil {
			t.Errorf("%s in a definition: %v", entry, err)
		}
	}
	for _, entry := range []string{"at:home"} {
		if CheckWritten(entry) == nil {
			t.Errorf("%s passed in a definition", entry)
		}
	}
	// In a runner's ceiling: never at.
	if CheckRunnerCeiling([]string{"at:/home"}) == nil || CheckRunnerCeiling([]string{"network", "send:/work/**"}) != nil {
		t.Error("a runner's ceiling takes at:/home, or refuses what it takes")
	}
	// In a start's list: send and at, in full.
	if err := CheckList([]string{"send:/work/**", "network", "at:/home"}); err != nil {
		t.Errorf("a full send entry in a list: %v", err)
	}
	for _, entry := range []string{"send:thermostats/*", "at:home"} {
		if CheckList([]string{entry}) == nil {
			t.Errorf("%s passed in a start's list", entry)
		}
	}
	// In a client's ceiling: send and at, in full.
	if err := CheckCeiling([]string{"at:/work", "send:/work/**", "network", "secret:*@*"}); err != nil {
		t.Errorf("a client's ceiling: %v", err)
	}
	for _, entry := range []string{"at:work", "send:work/**", "at:/${input.x}"} {
		if CheckCeiling([]string{entry}) == nil {
			t.Errorf("%s passed in a client's ceiling", entry)
		}
	}
	// An at entry in a ceiling's deny list is read, and refuses only itself.
	s := &Set{Layers: []Layer{{Name: "ceiling", Allow: []string{"all"}, Deny: []string{"at:/work"}}}}
	if s.Check(At, "/work") == nil || s.Check(At, "/home") != nil || s.Check(Env, "HOME") != nil {
		t.Error("an at deny entry was not read as one")
	}
}

func Test_permission_location_is_not_a_path(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	if err := os.MkdirAll(filepath.Join(dir, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	// A location is a name, compared as it is written: no link on the disk
	// is followed, and case counts.
	s := &Set{Layers: []Layer{allow("send:" + filepath.ToSlash(dir) + "/link/*")}}
	if s.Check(Send, filepath.ToSlash(dir)+"/real/a") == nil {
		t.Fatal("a location was matched through a link on the disk")
	}
	if s.Check(Send, filepath.ToSlash(dir)+"/link/a") != nil {
		t.Fatal("a location was not matched as written")
	}
	if MatchLocation("/home/Boiler", "/home/boiler") || !MatchLocation("/home/boiler", "/home/boiler") {
		t.Fatal("a location was matched in another case")
	}
}

func Test_permission_location_climbs_nowhere(t *testing.T) {
	for _, entry := range []string{"send:../x", "send:a/../b", "send:./x", "send:", "send:a//b", "send:a/", "send:/", "send:a/+/b", "send:/work/..", "at:/home/../work", "at:/",
		"send:/a#b", "send:../${input.x}", "send:a/../${input.x}", "send:${input.x}/", "send:${input.x}/../b"} {
		if readable(entry) == nil {
			t.Errorf("%q passed", entry)
		}
	}
	// The parts around an expression are checked, and the expression is
	// checked once it is filled.
	for _, entry := range []string{"send:${input.x}", "send:/work/${input.to}/inbox", "send:${input.a / 2}"} {
		if err := readable(entry); err != nil {
			t.Errorf("%q: %v", entry, err)
		}
	}
	for _, written := range []string{"../x", "a/../b", "/work/../shop", "+", ".work/../x", "a#b"} {
		if got, err := ReadLocation("/home", written); err == nil {
			t.Errorf("%q read as %q", written, got)
		}
	}
	// A dot that leads a part is part of its name.
	if got, err := ReadLocation("/home", ".work/agents/x"); err != nil || got != "/home/.work/agents/x" {
		t.Errorf(".work/agents/x read as %q (%v)", got, err)
	}
	// A tree's prefix is a location in full with no *, so that what is read
	// from it is never wider than it is written.
	for _, prefix := range []string{"/h*", "/home/*", "home", "/home/", "/home/../work", "/home//x", "/a#b"} {
		if got, err := ReadLocation(prefix, "boiler"); err == nil {
			t.Errorf("the prefix %q read boiler as %q", prefix, got)
		}
	}
	if got, err := ReadLocation("/", "boiler"); err != nil || got != "/boiler" {
		t.Errorf("boiler at / reads as %q (%v)", got, err)
	}
	// What is sent to is a location in full, and anything else matches
	// nothing, a pattern included.
	for _, c := range [][2]string{{"/home/**", "/home/../work/x"}, {"/home/*", "/home/"}, {"/home/*/b", "/home//b"},
		{"/home/**", "/home/*"}, {"/**", "home/a"}, {"/home/**", "/home/./a"}, {"/home/*", "/home/+"}} {
		if MatchLocation(c[0], c[1]) {
			t.Errorf("%s matched %q", c[0], c[1])
		}
	}
	if !MatchLocation("/**", "/") || !MatchLocation("/home/*", "/home/.work") {
		t.Error("a location in full was not matched")
	}
	s := &Set{Prefix: "/home", Layers: []Layer{allow("send:thermostats/**")}}
	if s.Check(Send, "/home/thermostats/../../work/x") == nil {
		t.Error("a send climbed out of the tree")
	}
}

func TestLayers(t *testing.T) {
	// What the deny list matches is refused whatever the allow list says;
	// what the allow list matches passes; anything else is refused.
	layer := Layer{Name: "one", Allow: []string{"fs.read:/srv/private/key", "disk"}, Deny: []string{"fs.read:/srv/private/**"}}
	s := set(layer)
	if r := s.Check(Read, "/srv/private/key"); r == nil || !strings.Contains(r.Fix, "take the deny entry fs.read:/srv/private/** out of one") {
		t.Fatalf("a denied read: %+v", r)
	}
	if r := s.Check(Read, "/srv/a"); r != nil {
		t.Fatalf("an allowed read: %v", r)
	}
	if r := s.Check(Net, "x.example:443"); r == nil {
		t.Fatal("a connection no entry allows passed")
	}
	// A job may do something only if every layer passes it, and a refusal
	// names every layer that refused.
	s = set(Layer{Name: "the definition", Allow: []string{"network", "fs.read:/srv/**", "exec:git"}},
		Layer{Name: "the start", Allow: []string{"network", "fs.read:/srv/reports/**"}},
		Layer{Name: "the client's ceiling", Allow: []string{"network", "disk"}, Fix: "job: enrol --allow %s"},
		Layer{Name: "the runner's ceiling", Allow: []string{"disk", "exec"}})
	if r := s.Check(Read, "/srv/reports/a"); r != nil {
		t.Fatalf("what every layer allows: %v", r)
	}
	if r := s.Check(Read, "/srv/a"); r == nil || r.Layer != "the start" || r.What != "fs.read:/srv/a" {
		t.Fatalf("refused by the start: %+v", r)
	}
	if r := s.Check(Net, "x.example:443"); r == nil || r.Layer != "the runner's ceiling" {
		t.Fatalf("refused by the runner's ceiling: %+v", r)
	}
	r := s.Check(Exec, "git")
	if r == nil || r.Layer != "the start and by the client's ceiling" || !strings.Contains(r.Fix, "job: enrol --allow exec:git") {
		t.Fatalf("refused by two layers: %+v", r)
	}
	if got := s.Used(); len(got) != 1 || got[0] != "fs.read:/srv/reports/a" {
		t.Fatalf("what was used: %v", got)
	}
}

func Test_permission_unreadable_deny_refuses_all(t *testing.T) {
	s := set(Layer{Name: "one", Allow: []string{"all"}, Deny: []string{"fs.raed:/x"}})
	if s.Check(Net, "x.example:1") == nil || s.Check(Env, "HOME") == nil {
		t.Fatal("a layer with a deny entry that cannot be read let something through")
	}
	// A location read from a prefix, with no prefix to read it from, cannot
	// be read.
	s = &Set{Layers: []Layer{{Name: "one", Allow: []string{"send:/home/**", "network"}, Deny: []string{"send:thermostats/*"}}}}
	if s.Check(Send, "/home/thermostats/kitchen") == nil || s.Check(Send, "/home/a") == nil || s.Check(Net, "x.example:1") == nil {
		t.Fatal("a send deny entry read from no prefix let something through")
	}
	if s.Denied(Net, "x.example:1") == nil {
		t.Fatal("a send deny entry read from no prefix was not denied by Denied")
	}
}

func Test_permission_program_name_is_not_a_path(t *testing.T) {
	if set(allow("exec:git")).Check(Exec, "/tmp/x/git") == nil {
		t.Fatal("exec:git allowed a path")
	}
	if set(allow("exec:/usr/bin/git")).Check(Exec, "git") == nil {
		t.Fatal("exec:/usr/bin/git allowed the bare name")
	}
	if set(allow("exec:*")).Check(Exec, "/tmp/x/git") == nil {
		t.Fatal("exec:* allowed a path")
	}
	if set(allow("exec:/usr/bin/git")).Check(Exec, "/usr/bin/git") != nil {
		t.Fatal("exec:/usr/bin/git did not allow its own path")
	}
}

func Test_permission_host_one_spelling_before_match(t *testing.T) {
	s := set(Layer{Name: "one", Allow: []string{"network"}, Deny: []string{"net:Meta.Internal.example", "net:169.254.169.254"}})
	for _, spelling := range []string{"meta.internal.example:80", "META.INTERNAL.EXAMPLE:80", "meta.internal.example.:80",
		"169.254.169.254:80", "[::ffff:169.254.169.254]:80"} {
		if s.Check(Net, spelling) == nil {
			t.Errorf("another spelling of a denied host slipped past: %s", spelling)
		}
	}
	if NormalHost("fe80::1%eth0") != "fe80::1" {
		t.Error("an address's zone is not dropped")
	}
}

func Test_permission_odd_host_name_refused_before_lookup(t *testing.T) {
	for _, host := range []string{"a b.example", "x.example/path", "user@x.example", "", "x.example\n"} {
		if CheckHost(host) == nil {
			t.Errorf("%q passed as a host's name", host)
		}
	}
	for _, host := range []string{"api.github.com", "db_1.internal", "10.0.0.5", "::1"} {
		if err := CheckHost(host); err != nil {
			t.Errorf("%q: %v", host, err)
		}
	}
}

func Test_permission_host_scope_not_an_address(t *testing.T) {
	for _, entry := range []string{"net:https://api.github.com", "net:api.github.com/v1", "net:user@host.example"} {
		if err := CheckWritten(entry); err == nil || !strings.Contains(err.Error(), "host alone") {
			t.Errorf("%s: %v", entry, err)
		}
	}
	for _, entry := range []string{"net:api.github.com", "net:db.internal:5432", "net:*.example.com", "all", "disk",
		"secret:T@net:x.example", "secret:T@net.unencrypted:x.example:8123", "secret:T@*", "fs.read:/srv/**", "exec:git", "env:HOME"} {
		if err := CheckWritten(entry); err != nil {
			t.Errorf("%s: %v", entry, err)
		}
	}
	for _, entry := range []string{"", "net", "net:", "file:/x", "secret:T", "secret:T@", "secret:T@env:HOME", "secret:T@net.unencrypted:http://x.example", "net.unencrypted:x.example", "secret:${x}@*"} {
		if CheckWritten(entry) == nil {
			t.Errorf("%q passed", entry)
		}
	}
}

func Test_permission_address_scope_has_four_parts(t *testing.T) {
	for _, scope := range []string{"10.*", "169.254.*", "*.*", "*.*.*", "**", "1*", "127.*.1", "10.*.*.*.*", "10.*:8080", "10"} {
		for _, entry := range []string{"net:" + scope, "secret:K@net:" + scope, "secret:K@net.unencrypted:" + scope} {
			if err := CheckWritten(entry); err == nil || !strings.Contains(err.Error(), "net:10.*.*.*") {
				t.Errorf("%s: %v", entry, err)
			}
		}
		if err := CheckCeiling([]string{"net:" + scope}); err == nil {
			t.Errorf("a ceiling took net:%s", scope)
		}
	}
	for _, entry := range []string{"net:10.*.*.*", "net:10.0.0.5", "net:10.0.*.5:8080", "net:*", "net:*:443", "net:*.example.com",
		"net:10.example.com", "net:fe80::*", "net:[::1]:443", "net:::ffff:10.0.0.5", "net:10.${input.rest}", "secret:K@net:10.*.*.*"} {
		if err := CheckWritten(entry); err != nil {
			t.Errorf("%s: %v", entry, err)
		}
	}
}

func Test_permission_scope_leading_part_resolved(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	if err := os.MkdirAll(filepath.Join(dir, "real", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	// A scope written through a link matches the real location of what is
	// under it, since a value is checked where it really points.
	s := set(allow("fs.read:" + filepath.Join(dir, "link") + "/**"))
	if r := s.Check(Read, filepath.Join(dir, "real", "sub", "a")); r != nil {
		t.Fatalf("a scope through a link: %v", r)
	}
	if got, err := RealPath(filepath.Join(dir, "link", "sub", "not-there-yet")); err != nil || got != filepath.Join(dir, "real", "sub", "not-there-yet") {
		t.Fatalf("a path through a link resolves to %s (%v)", got, err)
	}
	// A scope with no * that names a link matches where it points, and the
	// link itself, as a removal or a move checks it.
	if err := os.WriteFile(filepath.Join(dir, "real", "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "real", "file"), filepath.Join(dir, "real", "to-file")); err != nil {
		t.Fatal(err)
	}
	s = set(allow("fs.write:" + filepath.Join(dir, "link", "to-file")))
	for _, value := range []string{filepath.Join(dir, "real", "file"), filepath.Join(dir, "real", "to-file")} {
		if r := s.Check(Write, value); r != nil {
			t.Fatalf("a scope naming a link refused %s: %v", value, r)
		}
	}
	for _, value := range []string{filepath.Join(dir, "link", "to-file"), filepath.Join(dir, "real", "other")} {
		if s.Check(Write, value) == nil {
			t.Fatalf("a scope naming a link passed %s", value)
		}
	}
}

func Test_permission_resolved_name_is_not_a_pattern(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	if err := os.MkdirAll(filepath.Join(dir, "x*"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "xyz"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "x*"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	// The directory the link points to is called x*: its name is taken as it
	// is, and does not widen the scope to xyz.
	s := set(allow("fs.read:" + filepath.Join(dir, "link") + "/**"))
	if s.Check(Read, filepath.Join(dir, "x*", "a")) != nil {
		t.Fatal("the real directory is not allowed")
	}
	if s.Check(Read, filepath.Join(dir, "xyz", "a")) == nil {
		t.Fatal("a * in a directory's real name widened the scope")
	}
}

func Test_permission_address_scope_matches_only_an_address(t *testing.T) {
	s := set(allow("net:10.*.*.*", "secret:K@net:10.*.*.*"))
	if r := s.Check(Net, "10.0.3.7:443"); r != nil {
		t.Fatalf("an address pattern refused an address: %v", r)
	}
	// A name with the parts of the pattern is a name all the same, and
	// where it resolves to is anyone's choice.
	for _, value := range []string{"10.x.example.com:443", "10.0.3.example:443"} {
		if s.Check(Net, value) == nil {
			t.Fatalf("an address pattern passed the name %s", value)
		}
		if s.Check(Secret, "K@net:"+value) == nil {
			t.Fatalf("a secret bound to an address pattern was sent to the name %s", value)
		}
	}
	// A * in an address stays inside one part, as it does in a name. An
	// IPv6 address is one part.
	for scope, want := range map[string]bool{"127.*.*.*": true, "127.0.*.1": true, "127.*.*.2": false, "*.*.*.*": true,
		"12*.0.0.1": true, "1*.*.*.2": false} {
		s := set(allow("net:"+scope, "secret:K@net:"+scope))
		if got := s.Check(Net, "127.0.0.1:1") == nil; got != want {
			t.Errorf("net:%s passes 127.0.0.1: %v, want %v", scope, got, want)
		}
		if got := s.Check(Secret, "K@net:127.0.0.1:1") == nil; got != want {
			t.Errorf("secret:K@net:%s passes 127.0.0.1: %v, want %v", scope, got, want)
		}
	}
	if r := set(allow("net:fe80::*")).Check(Net, "[fe80::1]:443"); r != nil {
		t.Fatalf("net:fe80::* refused fe80::1: %v", r)
	}
	// * alone is not an address: it is every host.
	s = set(allow("net:*:443", "secret:K@net:*:443"))
	for _, value := range []string{"a.b.example.com:443", "10.0.3.7:443"} {
		if r := s.Check(Net, value); r != nil {
			t.Fatalf("net:*:443 refused %s: %v", value, r)
		}
		if r := s.Check(Secret, "K@net:"+value); r != nil {
			t.Fatalf("a secret bound to net:* was refused %s: %v", value, r)
		}
	}
	if s.Check(Net, "a.example:22") == nil {
		t.Fatal("net:*:443 passed port 22")
	}
	if s.AllowsAnAddress() {
		t.Fatal("net:* was taken as an address")
	}
}

func Test_permission_dangling_link_followed(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	if err := os.MkdirAll(filepath.Join(dir, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "elsewhere", "target"), filepath.Join(dir, "out", "report")); err != nil {
		t.Fatal(err)
	}
	// A link to a place that does not exist yet points there all the
	// same, and writing the link makes the file there.
	if got, err := RealPath(filepath.Join(dir, "out", "report")); err != nil || got != filepath.Join(dir, "elsewhere", "target") {
		t.Fatalf("a dangling link resolves to %s (%v)", got, err)
	}
	if err := os.Symlink("../elsewhere", filepath.Join(dir, "out", "rel")); err != nil {
		t.Fatal(err)
	}
	if got, err := RealPath(filepath.Join(dir, "out", "rel", "sub", "a")); err != nil || got != filepath.Join(dir, "elsewhere", "sub", "a") {
		t.Fatalf("a relative dangling link resolves to %s (%v)", got, err)
	}
}

func TestLinkRingRefused(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink(filepath.Join(dir, "b"), filepath.Join(dir, "a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "a"), filepath.Join(dir, "b")); err != nil {
		t.Fatal(err)
	}
	if _, err := RealPath(filepath.Join(dir, "a", "file")); err == nil {
		t.Fatal("a path through a ring of links was given a real location")
	}
}

func TestScratchNeedsAnEntry(t *testing.T) {
	if set(allow("fs.read:/srv/**")).Check(Write, "/scratch/job/notes.txt") == nil {
		t.Fatal("the scratch directory was written with no entry for it")
	}
	if r := set(allow("fs.write:**")).Check(Write, "/scratch/job/notes.txt"); r != nil {
		t.Fatalf("with an entry for the scratch directory: %v", r)
	}
	if set(allow("fs.write:**")).Check(Write, "/etc/passwd") == nil {
		t.Fatal("an entry for the scratch directory reached outside it")
	}
}

func TestRefusalLinePastes(t *testing.T) {
	s := set(allow())
	for kind, value := range map[string]string{Read: "/srv/a b/c", Net: "api.github.com:443", Exec: "git", Env: "HOME", Send: "/home/thermostats/kitchen"} {
		r := s.Check(kind, value)
		if r == nil || CheckWritten(r.What) != nil {
			t.Fatalf("the line %v cannot be written in a list", r)
		}
		if set(allow(r.What)).Check(kind, value) != nil {
			t.Fatalf("the line %s, pasted, does not allow what it was refused for", r.What)
		}
	}
	// A location is written in full, so the line pastes into a ceiling as
	// well as into a definition.
	if r := s.Check(Send, "/home/thermostats/kitchen"); r == nil || CheckCeiling([]string{r.What}) != nil {
		t.Fatalf("the line %v cannot be written in a ceiling", r)
	}
	if r := (&Set{Layers: []Layer{allow()}}).Check(At, "/home"); r == nil || r.What != "at:/home" || CheckCeiling([]string{r.What}) != nil {
		t.Fatalf("the line %v cannot be written in a ceiling", r)
	}
}

func TestRefusedCallNotesNothing(t *testing.T) {
	s := set(allow("net:api.github.com"))
	mark := s.Mark()
	if err := s.Check(Net, "api.github.com:443"); err != nil {
		t.Fatal(err)
	}
	if s.Check(Secret, "TOKEN@net:api.github.com:443") == nil {
		t.Fatal("a secret with no entry passed")
	}
	s.Reset(mark)
	if got := s.Used(); len(got) != 0 {
		t.Fatalf("a refused call left %v in the list of what was used", got)
	}
}

func TestDeclares(t *testing.T) {
	listed := []string{"fs.write:/srv/out/**"}
	for entry, want := range map[string]bool{"fs.write:/srv/out/a.md": true, "fs.write:/srv/**": true, "disk": true, "all": true,
		"fs.read:/srv/**": false, "network": false} {
		if got := Declares([]string{entry}, listed, ""); got != want {
			t.Errorf("%s declares %v: %v, want %v", entry, listed, got, want)
		}
	}
	if !Declares([]string{"exec:git"}, []string{"exec"}, "") || Declares([]string{"net:x"}, []string{"exec"}, "") {
		t.Error("a listed group stands for every scope of its kinds")
	}
	// A listed pattern holds what it matches, and no other entry of its kind.
	for _, c := range []struct {
		listed, entry string
		want          bool
	}{
		{"net:*.internal", "net:api.github.com", false},
		{"net:*.internal", "net:db.internal:5432", true},
		{"net:*.internal", "net:db.*", true},
		{"net:*.internal", "net:db.*:443", true},
		{"net:*.internal:22", "net:db.*:443", false},
		{"net:db.internal", "net:*.example.com", false},
		{"exec:*-deploy", "exec:git", false},
		{"exec:*-deploy", "exec:kube-*", true},
		{"fs.write:/srv/*/out", "fs.write:/srv/a/*", true},
		{"fs.write:/srv/*/out", "fs.write:/var/**", false},
		{"secret:DB_*@net:*.internal", "secret:*_PASSWORD@net:db.*", true},
		{"secret:DB_*@net:*.internal", "secret:API_KEY@net:db.internal", false},
		{"send:services/*", "send:*/lookup", true},
		{"send:services/*", "send:agents/*", false},
	} {
		if got := Declares([]string{c.entry}, []string{c.listed}, "/work"); got != c.want {
			t.Errorf("%s declares %s: %v, want %v", c.entry, c.listed, got, c.want)
		}
	}
	// A location in either list is read from the tree's prefix.
	listed = []string{"send:/work/**"}
	for entry, want := range map[string]bool{"send:/work/services/lookup": true, "send:services/lookup": true, "all": true,
		"send:/shop/helper": false, "send:/**": true, "network": false} {
		if got := Declares([]string{entry}, listed, "/work"); got != want {
			t.Errorf("%s declares %v: %v, want %v", entry, listed, got, want)
		}
	}
	if !Declares([]string{"send:/work/services/lookup"}, []string{"send:services/*"}, "/work") ||
		Declares([]string{"send:/shop/services/lookup"}, []string{"send:services/*"}, "/work") {
		t.Error("a listed relative location is read from the tree's prefix")
	}
}

func TestAllowsSecret(t *testing.T) {
	layers := []Layer{allow("secret:TOKEN@net:x.example"), allow("all")}
	if !AllowsSecret(layers, "TOKEN") || AllowsSecret(layers, "OTHER") {
		t.Fatal("a secret is sent only where every layer has an entry for it")
	}
}

func TestUsedEntriesPaste(t *testing.T) {
	s := set(allow("all"))
	if err := s.Check(Read, "/srv/a"); err != nil {
		t.Fatal(err)
	}
	if err := s.Check(Net, "api.github.com:443"); err != nil {
		t.Fatal(err)
	}
	if err := s.Check(Secret, "TOKEN@net:api.github.com:443"); err != nil {
		t.Fatal(err)
	}
	for _, used := range s.Used() {
		if err := CheckWritten(used); err != nil {
			t.Errorf("%s, noted as used, cannot be pasted into a list: %v", used, err)
		}
	}
}

// The scratch directory has another name for every job. What a job used
// there, and what it was refused there, is written as a place in it, so
// the line allows the same thing in the next job.
func TestEntryForAScratchPathWorksInTheNextJob(t *testing.T) {
	tried := []struct{ kind, value, entry string }{
		{Write, "out/note.txt", "fs.write:out/note.txt"},
		{Read, "", "fs.read:."},
		{Exec, "tool", "exec:./tool"},
		{Exec, "bin/tool", "exec:bin/tool"},
		{Secret, "TOKEN@fs.write:key", "secret:TOKEN@fs.write:key"},
		{Secret, "TOKEN@exec:tool", "secret:TOKEN@exec:./tool"},
	}
	// in gives a value as it is checked in a job: its path where it really
	// is, in that job's scratch directory.
	in := func(scratch, kind, value string) string {
		if kind != Secret {
			return strings.TrimSuffix(scratch+"/"+value, "/")
		}
		name, to, _ := strings.Cut(value, "@")
		toKind, path, _ := strings.Cut(to, ":")
		return name + "@" + toKind + ":" + scratch + "/" + path
	}
	first, refusing := set(allow("all")), set(allow())
	var used []string
	for _, c := range tried {
		if r := first.Check(c.kind, in("/scratch/job", c.kind, c.value)); r != nil {
			t.Fatal(r)
		}
		used = append(used, c.entry)
		r := refusing.Check(c.kind, in("/scratch/job", c.kind, c.value))
		if r == nil || r.What != c.entry || !strings.Contains(r.Fix, "add the line "+c.entry+" to") {
			t.Errorf("%s in the scratch directory was refused as %v", c.value, r)
		}
	}
	if got := first.Used(); strings.Join(got, " ") != strings.Join(used, " ") {
		t.Fatalf("what was used in the scratch directory is noted as %v", got)
	}
	next := &Set{Layers: []Layer{allow(first.Used()...)}, Scratch: "/scratch/next"}
	for _, c := range tried {
		if err := CheckWritten(c.entry); err != nil {
			t.Errorf("%s cannot be pasted into a list: %v", c.entry, err)
		}
		if r := next.Check(c.kind, in("/scratch/next", c.kind, c.value)); r != nil {
			t.Errorf("the entries of one job, pasted, do not allow the same in the next: %v", r)
		}
	}
	// A path outside the scratch directory is written whole.
	if err := first.Check(Read, "/scratch/jobs/a"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(first.Used(), " "), "fs.read:/scratch/jobs/a") {
		t.Fatalf("a path beside the scratch directory is noted as %v", first.Used())
	}
}

func Test_permission_all_only_in_a_list(t *testing.T) {
	// A layer with nothing in its lists allows nothing: there is no flag
	// or setting beside the lists.
	if (&Set{Layers: []Layer{{Name: "empty"}}}).Check(Env, "HOME") == nil {
		t.Fatal("an empty layer let something through")
	}
	if (&Set{Layers: []Layer{{Name: "all", Allow: []string{"all"}}}}).Check(Env, "HOME") != nil {
		t.Fatal("all in a list did not allow")
	}
}

// A pattern matches no location the store refuses.
func TestMatchLocationRefusesWhatTheStoreRefuses(t *testing.T) {
	for _, location := range []string{"/a/b\\c", "/a/b\x00c", "/a/b#c", "/a/+", "/a//b"} {
		if store.CheckLocation(location) == nil || MatchLocation("/a/**", location) {
			t.Errorf("%q: the store takes it: %v, a pattern matches it: %v", location, store.CheckLocation(location) == nil, MatchLocation("/a/**", location))
		}
	}
	if !MatchLocation("/a/*", "/a/.hidden") {
		t.Error("a part that starts with a dot is a part")
	}
}

// A pattern with many ** is matched against a long location in a moment,
// and matches what it did.
func Test_permission_pattern_matched_in_one_pass(t *testing.T) {
	pattern := strings.Repeat("/**/a", 20) + "/zz"
	location := strings.Repeat("/a", 40)
	done := make(chan bool, 1)
	go func() { done <- MatchLocation(pattern, location) || !MatchLocation(pattern, location+"/zz") }()
	select {
	case wrong := <-done:
		if wrong {
			t.Error("the pattern matched the wrong locations")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pattern was still being matched after 5 seconds")
	}
	for pattern, location := range map[string]string{"/**/b/**/c": "/b/x/c", "/a/**": "/a", "/**": "/", "/**/x*/**": "/q/xy"} {
		if !MatchLocation(pattern, location) {
			t.Errorf("%s does not match %s", pattern, location)
		}
	}
	for pattern, location := range map[string]string{"/**/b/c": "/b/x/c", "/a/**/b": "/a", "/**/x": "/x/y"} {
		if MatchLocation(pattern, location) {
			t.Errorf("%s matches %s", pattern, location)
		}
	}
}

// A secret's entry allows its destination, in every layer, and one bound to
// anywhere allows none. An approve: entry for the destination holds the job.
func Test_secret_entry_allows_its_destination(t *testing.T) {
	set := &Set{Layers: []Layer{
		{Name: "the job", Allow: []string{"secret:GITHUB_TOKEN@net:api.github.com", "secret:HOME@net.unencrypted:192.0.2.8:8123", "secret:DEPLOY@exec:deploy", "secret:TG_BOT@*"}},
		{Name: "the ceiling", Allow: []string{"secret:*@net:*.github.com", "secret:HOME@net.unencrypted:192.0.2.8", "exec", "secret:*@*"}},
	}}
	for _, c := range []struct {
		kind, value string
		passes      bool
	}{
		{Net, "api.github.com:443", true},
		{Net, "192.0.2.8:8123", true},
		{Exec, "deploy", true},
		{Net, "example.com:443", false},
		{Net, "192.0.2.8:22", false},
		{Exec, "git", false},
		{Read, "/etc/hosts", false},
	} {
		if got := set.Check(c.kind, c.value) == nil; got != c.passes {
			t.Errorf("%s:%s passes: %v, want %v", c.kind, c.value, got, c.passes)
		}
	}
	denied := &Set{Layers: []Layer{{Name: "the job", Allow: []string{"secret:K@net:a.example"}, Deny: []string{"net:a.example"}}}}
	if denied.Check(Net, "a.example:443") == nil {
		t.Error("a deny entry for the destination did not refuse it")
	}
	if !Declares([]string{"secret:K@net:api.github.com"}, []string{"net:api.github.com"}, "") || Declares([]string{"secret:K@*"}, []string{"net:api.github.com"}, "") {
		t.Error("a secret's entry declares its destination, and one bound to anywhere declares none")
	}
}

// An at: entry is a send: entry for every location at or under its prefix.
func Test_permission_at_entry_allows_sends_under_its_prefix(t *testing.T) {
	set := &Set{Layers: []Layer{{Name: "the ceiling", Allow: []string{"at:/work", "at:/labs/*"}}}}
	for location, passes := range map[string]bool{"/work": true, "/work/a": true, "/work/b/c": true, "/labs/x/a": true,
		"/shop/a": false, "/workshop": false, "/labs": false} {
		if got := set.Check(Send, location) == nil; got != passes {
			t.Errorf("a send to %s passes: %v, want %v", location, got, passes)
		}
	}
	if set.Check(At, "/work/a") == nil {
		t.Error("at:/work let a tree be submitted at /work/a")
	}
}

// A runs entry allows reading the runs at its prefix and under it, and an
// at entry is a runs entry for its prefix. Neither is in a group but all,
// and a runner's ceiling takes neither.
func Test_permission_runs_matches_at_and_under_a_prefix(t *testing.T) {
	for _, c := range []struct {
		allow string
		at    string
		want  bool
	}{
		{"runs:/home", "/home", true},
		{"runs:/home", "/home/rooms/hall", true},
		{"runs:/home", "/homes", false},
		{"runs:/home/rooms", "/home", false},
		{"at:/home", "/home/rooms/hall", true},
		{"at:/home", "/work", false},
		{"send:/home/**", "/home/rooms/hall", false},
		{"network", "/home", false},
		{"all", "/home", true},
	} {
		set := &Set{Layers: []Layer{{Name: "the list", Allow: []string{c.allow}}}}
		if got := set.Check(Runs, c.at) == nil; got != c.want {
			t.Errorf("%s allows runs at %s: %v, want %v", c.allow, c.at, got, c.want)
		}
	}
	if set := (&Set{Layers: []Layer{{Name: "the list", Allow: []string{"all"}, Deny: []string{"runs:/home"}}}}); set.Check(Runs, "/home/rooms") == nil {
		t.Errorf("a denied runs entry allows the runs under its prefix")
	}
	for _, entry := range []string{"runs:home", "runs:"} {
		if CheckWritten(entry) == nil {
			t.Errorf("%s is taken as written", entry)
		}
	}
	if CheckWritten("runs:/home") != nil || CheckCeiling([]string{"runs:/home"}) != nil || CheckRunnerCeiling([]string{"runs:/home"}) == nil {
		t.Errorf("runs:/home is written in a definition and a client's ceiling, and not in a runner's")
	}
}

// A brace inside a string of an expression does not end the expression, so
// the scope around it is read as the machine's own reader reads it.
func TestScopeExpressionEndsPastItsStrings(t *testing.T) {
	for written, want := range map[string]string{
		`net:${input.h + "}"}`:       "net:x",
		`net:${input.h + "}"}:443`:   "net:x:443",
		`fs.read:/a/${ {a: 1}.a }/b`: "fs.read:/a/x/b",
		`net:${input.h`:              "net:x",
	} {
		if got := withoutExpressions(written); got != want {
			t.Errorf("%s was read as %s, and should be %s", written, got, want)
		}
	}
	if end, err := ExprEnd(`input.h + "}"} after`); err != nil || end != 13 {
		t.Errorf("the end was %d, %v", end, err)
	}
}

// A layer that denies a secret to a host denies it there over any
// connection, whatever else lets it go, and Denied says so before Check.
func TestSecretDeniedToAHostOverAnyConnection(t *testing.T) {
	s := set(Layer{Name: "the definition", Allow: []string{"secret:K@*"}, Deny: []string{"secret:K@net:api.example"}})
	for _, value := range []string{"K@net:api.example:443", "K@net.unencrypted:api.example:80"} {
		if s.Denied(Secret, value) == nil {
			t.Errorf("Denied passes %s", value)
		}
		if r := s.Check(Secret, value); r == nil || !strings.HasPrefix(r.Fix, "take the deny entry secret:K@net:api.example") || strings.Contains(r.Fix, "not encrypted") {
			t.Errorf("Check of %s gave %v", value, r)
		}
	}
	if r := s.Check(Secret, "K@net.unencrypted:other.example:80"); r != nil {
		t.Errorf("a secret denied to one host was refused another: %v", r)
	}
}
