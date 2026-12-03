package runner

import (
	"cmp"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
	"github.com/dop251/goja/ast"
	"github.com/dop251/goja/parser"

	"github.com/zummed/corbie/blob"
	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/permission"
	"github.com/zummed/corbie/plugin"
	"github.com/zummed/corbie/plugin/yaml"
	"github.com/zummed/corbie/run"
)

// engine runs one script. A script is JavaScript and is the body of a
// function: its input is the job's input, and what it returns is the job's
// output. It starts with nothing; everything it can do outside itself is a
// call to a plugin.
type engine struct {
	vm  *goja.Runtime
	b   *begin
	job *plugin.Job
	ch  *channel
	// behind is what stands behind each value of the script's that the
	// script cannot see into: a blob, a secret, something open. It is kept
	// here, outside the script's reach, and nothing of it shows on the value.
	behind map[*goja.Object]any
	u8     *goja.Object // the constructor of the one type bytes have

	mu      sync.Mutex
	why     *machine.Error // why the script was stopped
	modules map[string]goja.Value
	// rejected is each promise rejected with no handler, in order.
	rejected []*goja.Promise
}

// The start of the function a script is the body of, and of the one a
// loaded file is. Neither has a line break, so a file's lines are counted
// as they were written.
const (
	scriptHead = `(function(input,job,emit,log,progress,require){"use strict";`
	fileHead   = `(function(exports,require){"use strict";`
)

func newEngine(b *begin, job *plugin.Job, ch *channel) *engine {
	vm := goja.New()
	vm.SetMaxCallStackSize(2000)
	// A source map named in a script is never read.
	vm.SetParserOptions(parser.WithDisableSourceMaps)
	e := &engine{vm: vm, b: b, job: job, ch: ch, modules: map[string]goja.Value{}, behind: map[*goja.Object]any{}}
	e.u8 = vm.Get("Uint8Array").ToObject(vm)
	setGlobals(vm)
	// A promise rejected with no handler is an error the script did not
	// catch. One given a handler later is taken off the list.
	vm.SetPromiseRejectionTracker(func(p *goja.Promise, op goja.PromiseRejectionOperation) {
		if op == goja.PromiseRejectionReject {
			e.rejected = append(e.rejected, p)
			return
		}
		e.rejected = slices.DeleteFunc(e.rejected, func(q *goja.Promise) bool { return q == p })
	})
	return e
}

// stop interrupts the script. A stop is not something a script can catch.
func (e *engine) stop(why *machine.Error) {
	e.mu.Lock()
	if e.why == nil {
		e.why = why
	}
	e.mu.Unlock()
	e.vm.Interrupt(why)
}

func (e *engine) stopped() *machine.Error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.why
}

// run runs the script and gives how it ended.
func (e *engine) run() (result *run.Result) {
	defer func() {
		if r := recover(); r != nil {
			result = failed(&machine.Error{Status: machine.StatusError, Error: e.job.Mask(fmt.Sprintf("the script's engine failed: %v", r))})
		}
	}()
	// A script is exactly one function body: text that closes the function
	// and opens something after it is refused before any of it runs.
	tree, program, err := compile("script", scriptHead, e.b.Script)
	if err != nil {
		return failed(&machine.Error{Status: machine.StatusError, Error: "the script cannot be read: " + err.Error()})
	}
	if !oneFunction(tree) {
		return failed(&machine.Error{Status: machine.StatusError,
			Error: "the script is not the body of one function: it closes the function it is given and opens something after it"})
	}
	for _, name := range plugin.Names() {
		module, err := e.module(name)
		if err != nil {
			return e.failure(err)
		}
		if err := e.vm.Set(name, module); err != nil {
			return e.failure(err)
		}
	}
	fn, err := e.vm.RunProgram(program)
	if err != nil {
		return e.failure(err)
	}
	call, _ := goja.AssertFunction(fn)
	// The input is what the machine gave the job, not what a plugin hands
	// back: it reaches the script as it is.
	input, err := e.toJS(e.b.Job.Input, asItIs)
	if err != nil {
		return e.failure(err)
	}
	info, jobRun := e.vm.NewObject(), e.vm.NewObject()
	if err := errors.Join(
		info.Set("request", e.b.Job.Request),
		info.Set("name", e.b.Job.Name),
		info.Set("attempt", e.b.Job.Attempt),
		jobRun.Set("id", e.b.Job.Run),
		jobRun.Set("machine", e.b.Job.Machine),
		info.Set("run", jobRun)); err != nil {
		return e.failure(err)
	}
	value, err := call(goja.Undefined(), input, info, e.vm.ToValue(e.emit), e.vm.ToValue(e.log), e.vm.ToValue(e.progress),
		e.vm.ToValue(e.require(e.b.Job.Path)))
	if err != nil {
		return e.failure(err)
	}
	if len(e.rejected) > 0 {
		return e.uncaught(e.rejected[0].Result(), e.rejected[0].Result().String())
	}
	output, err := e.leaving(value)
	if err != nil {
		return e.failure(err)
	}
	return &run.Result{Status: run.Done, Output: output}
}

// oneFunction says whether a parsed script is one function and nothing
// else.
func oneFunction(tree *ast.Program) bool {
	if len(tree.Body) != 1 {
		return false
	}
	statement, ok := tree.Body[0].(*ast.ExpressionStatement)
	if !ok {
		return false
	}
	_, ok = statement.Expression.(*ast.FunctionLiteral)
	return ok
}

var where = regexp.MustCompile(`(?:Line |:)(\d+):(\d+)`)

// compile reads a script or a loaded file as the body of the function its
// head opens. An error gives its place as the file was written.
func compile(name, head, source string) (*ast.Program, *goja.Program, error) {
	tree, err := parser.ParseFile(nil, name, head+source+"\n})", 0, parser.WithDisableSourceMaps)
	if err != nil {
		return nil, nil, errors.New(position(err.Error(), name, head, source))
	}
	program, err := goja.CompileAST(tree, true)
	if err != nil {
		return nil, nil, errors.New(position(err.Error(), name, head, source))
	}
	return tree, program, nil
}

// position gives an error as "<what> at line L, column C" in the file as it
// was written. The function Corbie adds opens on the file's first line,
// shifting only that line's columns, and closes after its last line: an
// error past the last line is the file ending where it cannot.
func position(text, name, head, source string) string {
	m := where.FindStringSubmatchIndex(text)
	if m == nil {
		return oneLine(text)
	}
	line, _ := strconv.Atoi(text[m[2]:m[3]])
	column, _ := strconv.Atoi(text[m[4]:m[5]])
	if line == 1 {
		column -= len(head)
	}
	// The compiler says what, then "at" and where; the parser says where
	// first and what after.
	what := strings.TrimSuffix(strings.TrimSpace(text[:m[0]]), ":")
	what = strings.TrimSuffix(strings.TrimSpace(strings.TrimSuffix(what, name)), " at")
	what = strings.TrimPrefix(what, "SyntaxError: ")
	if what == "" {
		what, _, _ = strings.Cut(strings.TrimSpace(text[m[1]:]), " (and ")
	}
	written := strings.TrimRight(source, " \t\r\n")
	if last := strings.Count(written, "\n") + 1; line > last {
		what, line, column = "Unexpected end", last, len(written)-strings.LastIndex(written, "\n")
	}
	return fmt.Sprintf("%s at line %d, column %d", oneLine(what), line, max(column, 1))
}

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

// frame is one call of an error's stack: its file, line and column.
var frame = regexp.MustCompile(`(?m)^\s*at (?:[^(\n]* \()?(.+):(\d+):(\d+)\(\d+\)\)?$`)

// thrownAt gives where a stack says its error was thrown: the innermost call
// in the script, or in one of the job's files, which it names. A call in a
// plugin's library or in code made as the script runs is passed over.
func (e *engine) thrownAt(stack string) string {
	for _, m := range frame.FindAllStringSubmatch(stack, -1) {
		file, head := m[1], fileHead
		if _, listed := e.b.Files[file]; !listed && file != "script" {
			continue
		}
		line, _ := strconv.Atoi(m[2])
		column, _ := strconv.Atoi(m[3])
		named := strings.TrimPrefix(file, "./") + " "
		if file == "script" {
			head, named = scriptHead, ""
		}
		if line == 1 {
			column -= len(head)
		}
		return fmt.Sprintf("thrown at %sline %d, column %d", named, line, max(column, 1))
	}
	return ""
}

// failure turns what stopped a script into the job's result.
func (e *engine) failure(err error) *run.Result {
	if why := e.stopped(); why != nil {
		return failed(why)
	}
	var refusal *permission.Refusal
	if errors.As(err, &refusal) {
		return failed(e.denial(refusal))
	}
	var thrown *goja.Exception
	if errors.As(err, &thrown) {
		return e.uncaught(thrown.Value(), thrown.String())
	}
	var overflow *goja.StackOverflowError
	if errors.As(err, &overflow) {
		return failed(&machine.Error{Status: machine.StatusError, Error: "the script calls itself without end"})
	}
	return failed(&machine.Error{Status: machine.StatusError, Error: oneLine(e.job.Mask(err.Error()))})
}

// uncaught turns a value the script threw, or rejected a promise with, and
// did not catch into the job's failure. text is the value and then the
// stack where it was thrown; an Error's own stack stands in for it.
func (e *engine) uncaught(value goja.Value, text string) *run.Result {
	obj, isObject := value.(*goja.Object)
	if isObject {
		if stack := obj.Get("stack"); stack != nil && !goja.IsUndefined(stack) {
			text = stack.String()
		}
	}
	// An error gives its message, as Node's err.message has it, with no
	// "Error: " before it. The message is searched for secrets before
	// anything is cut from it.
	message := value.String()
	if isObject {
		if m, ok := obj.Get("message").(goja.String); ok && m.String() != "" {
			message = m.String()
		}
	}
	message = e.job.Mask(message)
	// Where it was thrown is a line of the job's log, for a person: the
	// error is what a machine reads, and is the message alone.
	if place := e.thrownAt(strings.TrimPrefix(text, value.String())); place != "" {
		if err := e.ch.Emit(run.EmitLog, place); err != nil {
			return failed(&machine.Error{Status: machine.StatusError, Error: err.Error()})
		}
	}
	return failed(&machine.Error{Status: machine.StatusError, Error: message})
}

// denial is a refusal as a job's failure: what was tried, which layer
// refused it and what would fix it. What was tried can be something the
// other side chose, so it is searched for secrets like any text that
// leaves the job.
func (e *engine) denial(r *permission.Refusal) *machine.Error {
	return &machine.Error{Status: machine.StatusDenied, Error: e.job.Mask(r.Error()), Refused: e.job.Mask(r.What),
		Layer: r.Layer, Fix: e.job.Mask(r.Fix)}
}

// throw raises a plugin's error in the script. A refusal stops the job: the
// script cannot catch it and carry on.
func (e *engine) throw(err error) {
	var refusal *permission.Refusal
	if errors.As(err, &refusal) {
		e.stop(e.denial(refusal))
		panic(e.vm.NewGoError(err))
	}
	code, message := plugin.Failed, err.Error()
	var known *plugin.Error
	if errors.As(err, &known) {
		code, message = known.Code, known.Message
	}
	thrown, _ := e.vm.New(e.vm.Get("Error"), e.vm.ToValue(e.job.Mask(message)))
	_ = thrown.Set("code", code)
	panic(thrown)
}

// module gives a module as a script holds it: an object with its calls.
func (e *engine) module(name string) (goja.Value, error) {
	if v, ok := e.modules[name]; ok {
		return v, nil
	}
	m, ok := plugin.Find(name)
	if !ok {
		return nil, fmt.Errorf("this runner does not have the plugin %q (it has: %s)", name, strings.Join(plugin.Names(), ", "))
	}
	obj := e.vm.NewObject()
	e.modules[name] = obj
	for _, call := range sortedCalls(m.Calls) {
		if err := obj.Set(call, e.wrap(name, call, m.Calls[call])); err != nil {
			delete(e.modules, name)
			return nil, err
		}
	}
	if m.Library != "" {
		if err := e.load(name, m.Library, obj); err != nil {
			delete(e.modules, name)
			return nil, err
		}
	}
	return obj, nil
}

func sortedCalls(calls map[string]*plugin.Call) []string {
	names := make([]string, 0, len(calls))
	for name := range calls {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// load runs a library or a file written in script, which fills in exports.
// Its require reads a relative path from its own directory.
func (e *engine) load(name, source string, exports *goja.Object) error {
	_, program, err := compile(name, fileHead, source)
	if err != nil {
		return fmt.Errorf("the file %q cannot be read: %w", name, err)
	}
	fn, err := e.vm.RunProgram(program)
	if err != nil {
		return err
	}
	call, _ := goja.AssertFunction(fn)
	_, err = call(goja.Undefined(), exports, e.vm.ToValue(e.require(name)))
	return err
}

// require gives the require of the file at a path: a plugin or a library
// by its bare name, or one of the job's files by its path from that file's
// directory. A path is looked up only among the job's files, never on the
// runner's disk. A file of YAML or JSON gives its data, a .js or .cjs file
// runs, and any other file gives its text.
func (e *engine) require(from string) func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		name := call.Argument(0).String()
		if !strings.HasPrefix(name, "./") && !strings.HasPrefix(name, "../") {
			module, err := e.module(name)
			if err != nil {
				e.throw(plugin.Errorf(plugin.NotFound, "%v", err))
			}
			return module
		}
		// The job's files are named by clean paths that start with ./ or ../.
		file := path.Join(path.Dir(from), name)
		if file != ".." && !strings.HasPrefix(file, "../") {
			file = "./" + file
		}
		source, ok := e.b.Files[file]
		if !ok {
			e.throw(plugin.Errorf(plugin.NotFound, "the file %q is not among the files the job lists", file))
		}
		if v, ok := e.modules[file]; ok {
			return v
		}
		switch path.Ext(file) {
		case ".yaml", ".yml", ".json":
			data, err := yaml.Data([]byte(source))
			if err != nil {
				e.throw(plugin.Errorf(plugin.BadInput, "the file %q cannot be read: %v", file, err))
			}
			value, err := e.toJS(data, asItIs)
			if err != nil {
				e.throw(err)
			}
			e.modules[file] = value
			return value
		case ".js", ".cjs":
			// A script, which runs below.
		default:
			value := e.vm.ToValue(source)
			e.modules[file] = value
			return value
		}
		// The file is kept before it runs, so two files can require each
		// other, and dropped if it fails, so a require again fails again.
		exports := e.vm.NewObject()
		e.modules[file] = exports
		if err := e.load(file, source, exports); err != nil {
			delete(e.modules, file)
			var thrown *goja.Exception
			if errors.As(err, &thrown) {
				panic(thrown.Value())
			}
			e.throw(err)
		}
		return exports
	}
}

// arguments reads what a script gave a plugin's call: the one obvious thing
// first, then named options, or for a call that takes any number of things,
// all of them as the first.
func (e *engine) arguments(module, name string, c *plugin.Call, call goja.FunctionCall) (any, plugin.Options, error) {
	if c.Variadic {
		all := make([]any, len(call.Arguments))
		for i, arg := range call.Arguments {
			v, err := e.toGo(arg, "", 0)
			if err != nil {
				return nil, nil, err
			}
			all[i] = v
		}
		return all, plugin.Options{}, nil
	}
	first, err := e.toGo(call.Argument(0), "", 0)
	if err != nil {
		return nil, nil, err
	}
	options := plugin.Options{}
	if second := call.Argument(1); !goja.IsUndefined(second) && !goja.IsNull(second) {
		given, err := e.toGo(second, "", 0)
		if err != nil {
			return nil, nil, err
		}
		named, ok := given.(*plugin.Ordered)
		if !ok {
			return nil, nil, plugin.Errorf(plugin.BadInput, "%s.%s takes one thing and then named options, as %s.%s(thing, { option: value })", module, name, module, name)
		}
		options = named.Values
	}
	if len(call.Arguments) > 2 {
		return nil, nil, plugin.Errorf(plugin.BadInput, "%s.%s takes one thing and then named options", module, name)
	}
	return first, options, nil
}

// wrap makes a plugin's call a function of the script's.
func (e *engine) wrap(module, name string, c *plugin.Call) func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		first, options, err := e.arguments(module, name, c, call)
		if err != nil {
			e.throw(err)
		}
		// A call refused partway notes nothing as used. One that passed
		// every check and then failed keeps what it used.
		mark := e.job.Perms.Mark()
		result, err := c.Invoke(e.job, module, name, first, options)
		if err != nil {
			var refusal *permission.Refusal
			if errors.As(err, &refusal) {
				e.job.Perms.Reset(mark)
			}
			e.throw(err)
		}
		value, err := e.toJS(result, e.job.Mask)
		if err != nil {
			e.throw(err)
		}
		return value
	}
}

// emit sends a named value up while the script runs.
func (e *engine) emit(call goja.FunctionCall) goja.Value {
	_, isText := call.Argument(0).(goja.String)
	name := call.Argument(0).String()
	if !isText || name == "" || len(call.Arguments) > 2 {
		e.throw(plugin.Errorf(plugin.BadInput, "emit takes a name, which is text and not empty, and at most one value"))
	}
	if machine.Reserved(name) {
		e.throw(plugin.Errorf(plugin.BadInput, "no event can be emitted under the name %q, which Corbie gives a machine itself", name))
	}
	data, err := e.leaving(call.Argument(1))
	if err != nil {
		e.throw(err)
	}
	if err := e.ch.Emit(name, data); err != nil {
		e.throw(err)
	}
	return goja.Undefined()
}

func (e *engine) log(call goja.FunctionCall) goja.Value {
	var parts []string
	for _, arg := range call.Arguments {
		parts = append(parts, e.logged(arg))
	}
	if err := e.ch.Emit(run.EmitLog, e.job.Mask(strings.Join(parts, " "))); err != nil {
		e.throw(err)
	}
	return goja.Undefined()
}

// logged writes one argument of log as text: text as it is, data as JSON,
// and anything else, such as an Error or a Map, as JavaScript writes it.
func (e *engine) logged(arg goja.Value) string {
	if _, isText := arg.(goja.String); isText || goja.IsUndefined(arg) {
		return arg.String()
	}
	v, err := e.toGo(arg, "", 0)
	if err != nil {
		return arg.String()
	}
	shown := show(v)
	if text, isText := shown.(string); isText {
		return text
	}
	data, err := json.Marshal(shown, json.Deterministic(true))
	if err != nil {
		return arg.String()
	}
	return string(data)
}

func (e *engine) progress(call goja.FunctionCall) goja.Value {
	data := map[string]any{}
	for i, name := range []string{"done", "total"} {
		v, err := e.toGo(call.Argument(i), "", 0)
		if err != nil {
			e.throw(err)
		}
		if _, isNumber := v.(float64); isNumber {
			data[name] = v
		} else if i == 0 || !goja.IsUndefined(call.Argument(i)) {
			e.throw(plugin.Errorf(plugin.BadInput, "progress takes a number done and an optional number total"))
		}
	}
	if err := e.ch.Emit(run.EmitProgress, data); err != nil {
		e.throw(err)
	}
	return goja.Undefined()
}

// leaving turns a script's value into data that leaves the job, in an emit
// or in the result. A blob the job made is sent to the store now, and its
// reference stands in for it.
func (e *engine) leaving(v goja.Value) (any, error) {
	data, err := e.toGo(v, "", 0)
	if err != nil {
		return nil, err
	}
	return e.job.Leaving(data)
}

// show gives a value as a log line shows it.
func show(v any) any {
	switch v := v.(type) {
	case *plugin.Blob:
		return fmt.Sprintf("blob(%s, %d bytes)", v.Type, v.Size)
	case *plugin.Secret:
		return v.String()
	case plugin.Bytes:
		return fmt.Sprintf("bytes(%d)", len(v))
	case *plugin.Ordered:
		out := plugin.NewOrdered()
		for k, item := range v.All() {
			out.Set(k, show(item))
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = show(item)
		}
		return out
	}
	return v
}

var (
	bufferType = reflect.TypeFor[goja.ArrayBuffer]()
	listType   = reflect.TypeFor[[]any]()
)

// maxDepth is how deep a value may nest and still be turned into data.
const maxDepth = 200

// toGo turns a script's value into data: text, numbers, lists, maps, bytes,
// handles to secrets and blobs. A map keeps its keys in the script's order.
// The job's time limit is checked as it goes.
// at is the value's place in the whole value, as a.b[1], for its errors.
func (e *engine) toGo(v goja.Value, at string, depth int) (any, error) {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return nil, nil
	}
	if depth > maxDepth {
		return nil, plugin.Errorf(plugin.BadInput, "a value is nested too deep to be turned into data")
	}
	if why := e.stopped(); why != nil {
		return nil, plugin.Errorf(plugin.TimedOut, "%s", why.Error)
	}
	obj, isObject := v.(*goja.Object)
	if !isObject {
		if _, symbol := v.(*goja.Symbol); symbol {
			return nil, notData(at, "a Symbol")
		}
		switch x := v.Export().(type) {
		case string, bool:
			return x, nil
		case float64:
			if math.IsNaN(x) || math.IsInf(x, 0) {
				return nil, notData(at, v.String())
			}
			return x, nil
		case int64:
			return float64(x), nil
		case int:
			return float64(x), nil
		}
		// The one value left is a BigInt.
		return nil, notData(at, "a BigInt")
	}
	// A value is asked its type; it is never first converted out of the
	// engine to find out.
	if held, ok := e.behind[obj]; ok {
		return held, nil
	}
	if _, isFunction := goja.AssertFunction(obj); isFunction {
		return nil, notData(at, "a function")
	}
	// Bytes: a buffer, or any view of one, from its offset for its length.
	kind, exported := kindOf(obj), obj.ExportType()
	switch {
	case exported == bufferType:
		if buffer, ok := obj.Export().(goja.ArrayBuffer); ok {
			return plugin.Bytes(slices.Clone(buffer.Bytes())), nil
		}
	case exported != nil && exported.Kind() == reflect.Slice && exported != listType, kind == "DataView":
		if buffer, ok := obj.Get("buffer").(*goja.Object); ok && buffer.ExportType() == bufferType {
			all := buffer.Export().(goja.ArrayBuffer).Bytes()
			offset, length := int(obj.Get("byteOffset").ToInteger()), int(obj.Get("byteLength").ToInteger())
			if length == 0 || offset < 0 || offset+length > len(all) {
				return plugin.Bytes{}, nil
			}
			return plugin.Bytes(slices.Clone(all[offset : offset+length])), nil
		}
	}
	switch kind {
	case "Object":
	case "Date":
		instant, ok := obj.Export().(time.Time)
		if !ok {
			return nil, notData(at, "an invalid Date")
		}
		return instant.UTC().Format(time.RFC3339Nano), nil
	case "Array":
		length := int(obj.Get("length").ToInteger())
		list := make([]any, 0, min(length, 1024))
		for i := range length {
			if i%4096 == 4095 {
				if why := e.stopped(); why != nil {
					return nil, plugin.Errorf(plugin.TimedOut, "%s", why.Error)
				}
			}
			index := strconv.Itoa(i)
			item, err := e.toGo(obj.Get(index), at+"["+index+"]", depth+1)
			if err != nil {
				return nil, err
			}
			list = append(list, item)
		}
		return list, nil
	default:
		return nil, notData(at, aOrAn(kind))
	}
	out := plugin.NewOrdered()
	for _, key := range obj.Keys() {
		item, err := e.toGo(obj.Get(key), keyAt(at, key), depth+1)
		if err != nil {
			return nil, err
		}
		out.Set(key, item)
	}
	return out, nil
}

// notData is the error of a value that is not data, with its place in the
// whole value when it is inside one.
func notData(at, what string) error {
	if at != "" {
		what = at + ": " + what
	}
	return plugin.Errorf(plugin.BadInput, "%s is not data", what)
}

// keyAt is the place of a map's key.
func keyAt(at, key string) string {
	if at == "" {
		return key
	}
	return at + "." + key
}

// kindOf names what an object is, as Object.prototype.toString does: by
// the tag it is given, such as Map or Promise, or else by its class.
func kindOf(obj *goja.Object) string {
	if tag := obj.GetSymbol(goja.SymToStringTag); tag != nil {
		if name, ok := tag.Export().(string); ok {
			return name
		}
	}
	return obj.ClassName()
}

// aOrAn puts "a" or "an" before a name.
func aOrAn(name string) string {
	if name != "" && strings.ContainsRune("AEIOU", rune(name[0])) {
		return "an " + name
	}
	return "a " + name
}

// holding makes a script's value that stands for something the script
// cannot see into: a blob, a secret, something open. It shows only what is
// set on it.
func (e *engine) holding(behind any) *goja.Object {
	obj := e.vm.NewObject()
	e.behind[obj] = behind
	return obj
}

// asItIs is text that goes to the script unchanged.
func asItIs(text string) string { return text }

// toJS turns data into a script's value. Each text in it is given as text
// says: what a plugin hands back is searched for secrets on its way in.
// Bytes in a text that are not UTF-8 are given as U+FFFD, as the script
// reads them, so that what it hands on is what it read.
func (e *engine) toJS(v any, text func(string) string) (goja.Value, error) {
	switch v := v.(type) {
	case nil:
		return goja.Null(), nil
	case string:
		return e.vm.ToValue(strings.ToValidUTF8(text(v), "\uFFFD")), nil
	case bool, float64, int, int64:
		return e.vm.ToValue(v), nil
	case plugin.Bytes:
		return e.vm.New(e.u8, e.vm.ToValue(e.vm.NewArrayBuffer(slices.Clone(v))))
	case []byte:
		return e.toJS(plugin.Bytes(v), text)
	case blob.Ref:
		return e.toJS(plugin.StoredBlob(v), text)
	case *plugin.Blob:
		obj := e.holding(v)
		if err := errors.Join(obj.Set("type", v.Type), obj.Set("size", v.Size)); err != nil {
			return nil, err
		}
		return obj, nil
	case *plugin.Secret:
		// Every way of turning a handle into text throws; it never gives a
		// stand-in text.
		obj := e.holding(v)
		refuse := e.vm.ToValue(func(goja.FunctionCall) goja.Value {
			panic(e.vm.NewTypeError("a secret cannot be turned into text, compared, measured or read: a handle goes only into a plugin's call"))
		})
		for _, name := range []string{"toString", "toJSON", "valueOf", "toLocaleString"} {
			if err := obj.DefineDataProperty(name, refuse, goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_FALSE); err != nil {
				return nil, err
			}
		}
		if err := obj.DefineDataPropertySymbol(goja.SymToPrimitive, refuse, goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_FALSE); err != nil {
			return nil, err
		}
		return obj, nil
	case *plugin.Object:
		obj := e.holding(v)
		for _, name := range sortedCalls(v.Calls) {
			if err := obj.Set(name, e.wrap(cmp.Or(v.Name, "object"), name, v.Calls[name])); err != nil {
				return nil, err
			}
		}
		closeIt := v.Close
		if closeIt != nil {
			e.job.OnEnd(func() { _ = closeIt() })
		}
		err := obj.Set("close", func(goja.FunctionCall) goja.Value {
			if closeIt != nil {
				if err := closeIt(); err != nil {
					e.throw(err)
				}
			}
			return goja.Undefined()
		})
		if err == nil && v.Calls["next"] != nil {
			// Something that gives one thing after another is walked as
			// the language walks anything: for (const item of it).
			err = obj.SetSymbol(goja.SymIterator, func(goja.FunctionCall) goja.Value { return obj })
		}
		if err != nil {
			return nil, err
		}
		return obj, nil
	case []string:
		list := make([]any, len(v))
		for i, item := range v {
			list[i] = item
		}
		return e.toJS(list, text)
	case []any:
		items := make([]any, len(v))
		for i, item := range v {
			value, err := e.toJS(item, text)
			if err != nil {
				return nil, err
			}
			items[i] = value
		}
		return e.vm.NewArray(items...), nil
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		return e.toJS(&plugin.Ordered{Keys: keys, Values: v}, text)
	case *plugin.Ordered:
		if v == nil {
			return e.vm.NewObject(), nil
		}
		if ref, ok := blob.AsRef(v.Values); ok {
			return e.toJS(plugin.StoredBlob(ref), text)
		}
		obj := e.vm.NewObject()
		for k, item := range v.All() {
			value, err := e.toJS(item, text)
			if err != nil {
				return nil, err
			}
			// A key is defined, not assigned: assigned, __proto__ would
			// replace the map's prototype and be lost.
			if err := obj.DefineDataProperty(k, value, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_TRUE); err != nil {
				return nil, err
			}
		}
		return obj, nil
	}
	return nil, fmt.Errorf("a plugin gave a %T, which is not data a script can hold", v)
}
