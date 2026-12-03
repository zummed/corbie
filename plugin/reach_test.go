package plugin_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// What a plugin that comes with Corbie may be built from. A package that
// cannot reach outside the process is used freely. One that can is used
// only by the names listed for it, none of which opens anything but a
// zone file: the opening is done by the Job. Of Corbie itself a plugin
// uses the public package and no other part, as an extension does, but for
// the zone names and the rule timers use.
var (
	// inside are the packages with no way out of the process.
	inside = []string{
		"archive/tar", "archive/zip", "bufio", "bytes", "compress/gzip", "context",
		"crypto", "crypto/aes", "crypto/cipher", "crypto/ecdsa", "crypto/ed25519", "crypto/hmac", "crypto/md5", "crypto/rand",
		"crypto/rsa", "crypto/sha1", "crypto/sha256", "crypto/sha512",
		"encoding/base64", "encoding/csv", "encoding/hex", "encoding/json/jsontext", "encoding/json/v2", "encoding/pem", "encoding/xml",
		"errors", "fmt", "hash", "io", "io/fs", "math", "net/url", "regexp", "runtime/debug", "slices", "sort", "strconv", "strings", "time", "unicode",
		"golang.org/x/net/html", "golang.org/x/net/html/charset", "go.yaml.in/yaml/v3",
		"github.com/zummed/corbie/plugin", "github.com/zummed/corbie/plugin/llm",
	}
	// outward are the packages that can reach outside, with the names of
	// each that a plugin may use.
	outward = map[string][]string{
		// A connection is a value the Job hands over, and an address is
		// text to take apart.
		"net": {"Conn", "Addr", "SplitHostPort", "JoinHostPort"},
		// A program is started by the Job; a plugin reads how it ended.
		"os/exec": {"ExitError"},
		"os":      {"ErrDeadlineExceeded"},
		// Encryption is put over a connection the Job opened, and a plugin
		// reads why a certificate was not trusted.
		"crypto/tls": {"Config", "Client", "CertificateVerificationError"},
		// A key is read from text a script gave. The certificates the
		// machine trusts are in its files, and are not a plugin's to read.
		"crypto/x509": {"ParsePKCS8PrivateKey", "ParsePKCS1PrivateKey", "ParseECPrivateKey", "ParsePKIXPublicKey"},
		// A web client is the Job's to build, with WebClient: a plugin
		// makes a request and reads headers and a status.
		"net/http": {"Request", "Header", "NewRequestWithContext", "StatusSwitchingProtocols"},
		// The libraries wrapped, each handed a connection or a client.
		"github.com/coder/websocket": {"Dial", "DialOptions", "Conn", "MessageType", "MessageText", "MessageBinary",
			"CloseStatus", "StatusNormalClosure", "StatusGoingAway"},
		"golang.org/x/crypto/ssh": {"NewClientConn", "NewClient", "ClientConfig", "AuthMethod", "Password", "KeyboardInteractive",
			"PublicKeys", "ParsePrivateKey", "ParseAuthorizedKey", "HostKeyCallback", "InsecureIgnoreHostKey", "PublicKey",
			"FingerprintSHA256", "ExitError", "KeyAlgoRSA", "KeyAlgoRSASHA256", "KeyAlgoRSASHA512"},
		// The zone names and the rule for a time of day that timers use,
		// which time gives a script. Zone reads the runner's zone files.
		"github.com/zummed/corbie/machine": {"Zone", "At"},
	}
	// files are the names only the plugin for files uses. Its work is
	// files, and each of its calls that touches one asks the Job where.
	files = map[string][]string{
		"os": {"Stat", "Lstat", "ReadFile", "ReadDir", "OpenFile", "MkdirAll", "Remove", "RemoveAll", "Rename",
			"O_WRONLY", "O_CREATE", "O_TRUNC", "O_APPEND"},
		"path/filepath": {"WalkDir", "Join", "Dir", "Base", "ToSlash"},
	}
	// asked are the Job's calls that give a path.
	asked = []string{"Path", "Entry"}
	// kept are the parts of the Job that are Corbie's to use and not a
	// plugin's: the layers every check is made against, the secrets'
	// values, and who is told the forms a value leaves in.
	kept = []string{"Perms", "Secrets", "Noted"}
)

// reach reads the source a plugin is built from, in one directory, and lists
// each place it uses something that is not on the lists above.
func reach(t *testing.T, dir string, forFiles bool) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, filepath.Join(dir, entry.Name()), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		say := func(at token.Pos, format string, args ...any) {
			found = append(found, fmt.Sprintf("%s: %s", set.Position(at), fmt.Sprintf(format, args...)))
		}
		// The packages the file uses, by the name it knows each by.
		packages := map[string]string{}
		for _, imported := range file.Imports {
			path, _ := strconv.Unquote(imported.Path.Value)
			name := path[strings.LastIndex(path, "/")+1:]
			if path == "encoding/json/v2" {
				name = "json"
			}
			if imported.Name != nil {
				name = imported.Name.Name
			}
			_, reaches := outward[path]
			_, forFile := files[path]
			switch {
			case name == "." || name == "_":
				say(imported.Pos(), "%s is brought in without a name, so what is used of it cannot be told", path)
			case !slices.Contains(inside, path) && !reaches && !(forFiles && forFile):
				say(imported.Pos(), "%s is not a package a plugin is built from", path)
			}
			packages[name] = path
		}
		used := func(n ast.Node) (path, name string, ok bool) {
			sel, isSel := n.(*ast.SelectorExpr)
			if !isSel {
				return "", "", false
			}
			x, isIdent := sel.X.(*ast.Ident)
			if !isIdent || x.Obj != nil {
				return "", "", false
			}
			path, ok = packages[x.Name]
			return path, sel.Sel.Name, ok
		}
		// A websocket is opened only with a web client given, which is the
		// Job's WebClient: opened any other way it connects by itself.
		whole := map[ast.Node]bool{}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			path, name, ok := used(lit.Type)
			if !ok {
				return true
			}
			keys := map[string]ast.Expr{}
			for _, element := range lit.Elts {
				if pair, ok := element.(*ast.KeyValueExpr); ok {
					if key, ok := pair.Key.(*ast.Ident); ok {
						keys[key.Name] = pair.Value
					}
				}
			}
			switch path + "." + name {
			case "github.com/coder/websocket.DialOptions":
				whole[lit.Type] = true
				if keys["HTTPClient"] == nil {
					say(lit.Pos(), "a websocket opened with no web client of its own connects by itself")
				}
			}
			return true
		})
		ast.Inspect(file, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && slices.Contains(kept, sel.Sel.Name) {
				// Whatever name the plugin knows the Job by.
				say(n.Pos(), "the Job's %s is Corbie's to use: a plugin asks the Job, and makes no check and takes no value by itself", sel.Sel.Name)
			}
			if call, ok := n.(*ast.CallExpr); ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Port" && len(call.Args) == 0 {
					say(n.Pos(), "the connection a web address is reached over is the Job's to say: a secret is revealed for that connection and no other, by RevealTo")
				}
			}
			path, name, ok := used(n)
			if !ok {
				return true
			}
			switch {
			case slices.Contains(inside, path), slices.Contains(outward[path], name), forFiles && slices.Contains(files[path], name):
			default:
				say(n.Pos(), "%s.%s is the operating system's own means, a library's, or a part of Corbie outside the public package, and not something the Job hands over", path, name)
			}
			if path+"."+name == "github.com/coder/websocket.DialOptions" && !whole[n] {
				say(n.Pos(), "%s.%s is made here some way other than whole, with its way to connect given", path, name)
			}
			return true
		})
		if !forFiles {
			continue
		}
		// In the plugin for files, a call that touches the disk asks the
		// Job where, itself or by the one helper that does.
		helpers := []string{}
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Body != nil && callsJob(fn.Body, asked) {
				helpers = append(helpers, fn.Name.Name)
			}
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			touches, asks := token.NoPos, false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if path, name, ok := used(n); ok && path == "os" && slices.Contains(files[path], name) && !strings.HasPrefix(name, "O_") {
					touches = n.Pos()
				}
				if call, ok := n.(*ast.CallExpr); ok {
					if helper, ok := call.Fun.(*ast.Ident); ok && slices.Contains(helpers, helper.Name) {
						asks = true
					}
				}
				return true
			})
			if touches.IsValid() && !asks && !callsJob(fn.Body, asked) {
				say(touches, "%s touches the disk and does not ask the Job for the path", fn.Name.Name)
			}
		}
	}
	return found
}

// callsJob says whether a piece of source calls one of the Job's named
// calls, whatever name it knows the Job by.
func callsJob(n ast.Node, names []string) bool {
	calls := false
	if n == nil {
		return false
	}
	ast.Inspect(n, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && slices.Contains(names, sel.Sel.Name) {
				calls = true
			}
		}
		return true
	})
	return calls
}

func Test_plugin_bundled_reach_only_through_ways_out(t *testing.T) {
	// Every plugin that comes with Corbie is one the bundle brings in.
	set := token.NewFileSet()
	bundle, err := parser.ParseFile(set, filepath.Join("bundled", "bundled.go"), nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	const own = "github.com/zummed/corbie/plugin/"
	checked := 0
	for _, imported := range bundle.Imports {
		path, _ := strconv.Unquote(imported.Path.Value)
		dir, isOwn := strings.CutPrefix(path, own)
		if !isOwn {
			t.Errorf("the bundle brings in %s, which is not a plugin of Corbie's", path)
			continue
		}
		checked++
		for _, finding := range reach(t, filepath.FromSlash(dir), dir == "fs") {
			t.Error(finding)
		}
	}
	if checked < 16 {
		t.Fatalf("only %d plugins were read", checked)
	}

	// The check finds each of the ways a plugin could reach outside by
	// itself, in a plugin written to do so.
	bad := t.TempDir()
	source := `package bad

import (
	"net"
	nethttp "net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"syscall"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
	"github.com/zummed/corbie/plugin"
)

func reach(job *plugin.Job) {
	net.Dial("tcp", "example.com:80")                 // line 18
	(&net.Dialer{}).Dial("tcp", "example.com:80")     // line 19
	net.LookupHost("example.com")                     // line 20
	nethttp.Get("http://example.com/")                // line 21
	nethttp.DefaultClient.Do(nil)                     // line 22
	(&nethttp.Client{}).Do(nil)                       // line 23
	_ = &nethttp.Transport{Proxy: nethttp.ProxyFromEnvironment, DialContext: nil} // line 24
	var client nethttp.Client                         // line 25
	client.Do(nil)
	os.Getenv("HOME")                                 // line 27
	os.ReadFile("/etc/passwd")                        // line 28
	os.UserHomeDir()                                  // line 29
	exec.Command("sh").Run()                          // line 30
	user.Current()                                    // line 31
	filepath.Glob("/etc/*")                           // line 32
	syscall.Getenv("HOME")                            // line 33
	ssh.Dial("tcp", "example.com:22", nil)            // line 34
	websocket.Dial(nil, "wss://example.com/", &websocket.DialOptions{}) // line 35
	job.Dial(nil, "example.com:80")
}

type held struct{ j *plugin.Job }

func (h held) reach(u interface{ Port() string }) {
	_ = h.j.Perms                                     // line 42
	_ = u.Port()                                      // line 43
}
`
	if err := os.WriteFile(filepath.Join(bad, "bad.go"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	findings := strings.Join(reach(t, bad, false), "\n")
	for _, line := range []int{18, 19, 20, 21, 22, 23, 24, 25, 27, 28, 29, 30, 31, 32, 33, 34, 35, 42, 43} {
		if !strings.Contains(findings, fmt.Sprintf("bad.go:%d:", line)) {
			t.Errorf("line %d of the plugin written to reach outside was not found:\n%s", line, strings.Split(source, "\n")[line-1])
		}
	}
	// A plugin uses no part of Corbie but the public package, and of the
	// Job neither its layers nor its secrets' values.
	source = `package bad

import (
	"github.com/zummed/corbie/blob"       // line 4
	"github.com/zummed/corbie/permission" // line 5
	"github.com/zummed/corbie/plugin"
	"crypto/x509"
)

func core(job *plugin.Job, opt plugin.ProgramOptions) {
	job.Perms.Peek(permission.Read, "/etc/passwd") // line 11
	_ = job.Secrets["K"]                           // line 12
	_ = blob.TypeOf("a.txt")                       // line 13
	x509.SystemCertPool()                          // line 14
	job.Noted = nil                                // line 15
	job.Whole("network")
	job.MayRead("/etc/passwd")
	job.Sent("K")
	opt.Input = nil
	_ = plugin.Refusal(nil)
	_ = plugin.TypeOf("a.txt")
	x509.ParsePKIXPublicKey(nil)
}
`
	if err := os.Remove(filepath.Join(bad, "bad.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "core.go"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	got := reach(t, bad, false)
	findings = strings.Join(got, "\n")
	for _, line := range []int{4, 5, 11, 12, 13, 14, 15} {
		if !strings.Contains(findings, fmt.Sprintf("core.go:%d:", line)) {
			t.Errorf("line %d of the plugin written to use Corbie's own parts was not found:\n%s", line, strings.Split(source, "\n")[line-1])
		}
	}
	for _, finding := range got {
		if at := strings.SplitN(finding, ":", 3); len(at) < 3 || !slices.Contains([]string{"4", "5", "11", "12", "13", "14", "15"}, at[1]) {
			t.Errorf("what a plugin may use of the public package was found: %s", finding)
		}
	}
	if err := os.Remove(filepath.Join(bad, "core.go")); err != nil {
		t.Fatal(err)
	}
	// In the plugin for files, the disk is touched only where the Job was
	// asked for the path.
	source = `package fs

import (
	"os"

	"github.com/zummed/corbie/plugin"
)

func asks(job *plugin.Job, given string) (string, error) { return job.Path(given, false) }

func good(job *plugin.Job, given string) {
	real, _ := asks(job, given)
	os.ReadFile(real)
}

func alsoGood(job *plugin.Job, given string) {
	real, _ := job.Entry(given)
	os.Remove(real)
}

func bad(job *plugin.Job, given string) {
	os.ReadFile(given) // line 22
	os.Getenv("HOME")  // line 23
}
`
	if err := os.WriteFile(filepath.Join(bad, "fs.go"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	got = reach(t, bad, true)
	if len(got) != 2 || !strings.Contains(got[0], "fs.go:23:") || !strings.Contains(got[1], "fs.go:22:") {
		t.Errorf("in a plugin for files written to reach outside, the check found:\n%s", strings.Join(got, "\n"))
	}
}

// ownReach lists what the public package itself uses of the packages that
// reach outside the process. The package is the Job, which opens what a
// plugin asks for after its check, so each use here is one a reader has
// looked at: a new one fails the test until it is added.
var ownReach = map[string][]string{
	// A file at a path the Job gave after its check, and a file or a
	// directory made in the job's scratch directory.
	"os": {"CreateTemp", "ErrDeadlineExceeded", "File", "IsNotExist", "IsPermission", "MkdirTemp", "Open", "Stat"},
	// A program, started after the check of Program.
	"os/exec": {"Cmd", "CommandContext"},
	// A connection, opened after the check of Dial, and the lookup of a
	// name the check passed.
	"net": {"Conn", "Dialer", "Error", "JoinHostPort", "ParseIP", "Resolver", "SplitHostPort"},
	// The web client of WebClient, which connects through Dial.
	"net/http": {"Client", "ErrUseLastResponse", "Header", "Request", "Transport"},
}

// The public package reaches outside the process only by the uses listed.
func Test_plugin_package_reach_is_listed(t *testing.T) {
	reaching := []string{"os", "os/exec", "os/user", "net", "net/http", "syscall"}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string][]string{}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), entry.Name(), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		packages := map[string]string{}
		for _, imported := range file.Imports {
			path, _ := strconv.Unquote(imported.Path.Value)
			name := path[strings.LastIndex(path, "/")+1:]
			if imported.Name != nil {
				name = imported.Name.Name
			}
			if slices.Contains(reaching, path) {
				packages[name] = path
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if x, ok := sel.X.(*ast.Ident); ok && x.Obj == nil && packages[x.Name] != "" {
				if path := packages[x.Name]; !slices.Contains(found[path], sel.Sel.Name) {
					found[path] = append(found[path], sel.Sel.Name)
				}
			}
			return true
		})
	}
	for _, path := range reaching {
		slices.Sort(found[path])
		if !slices.Equal(found[path], ownReach[path]) {
			t.Errorf("the public package uses of %s:\n  %q\nand the list holds:\n  %q", path, found[path], ownReach[path])
		}
	}
}
