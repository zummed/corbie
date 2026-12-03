package plugin

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/zummed/corbie/blob"
)

// Contents gives the bytes of something a script hands a plugin as
// contents: text, bytes or a blob. The second result is the type such
// contents have.
func (j *Job) Contents(v any) ([]byte, string, error) {
	switch v := v.(type) {
	case string:
		return []byte(v), "text/plain", nil
	case Bytes:
		return v, "application/octet-stream", nil
	case *Blob:
		data, err := v.All(j)
		return data, v.Type, err
	case *Secret:
		return nil, "", Errorf(BadInput, "a secret is not contents: it can go only where a plugin's page says a secret may")
	}
	return nil, "", Errorf(BadInput, "contents are text, bytes or a blob, and this is %s", KindOf(v))
}

// KindOf names a value a script gives a plugin as the script writes it.
func KindOf(v any) string {
	switch v.(type) {
	case nil:
		return "null or undefined"
	case string:
		return "text"
	case float64:
		return "a number"
	case bool:
		return "true or false"
	case []any:
		return "a list"
	case *Ordered, map[string]any:
		return "a map"
	case Bytes:
		return "bytes"
	case *Blob:
		return "a blob"
	case *Secret:
		return "a secret"
	case *Object:
		return "an object a plugin gives"
	}
	return "a handle"
}

// JSON writes data as JSON: a map a script gave with its keys in their
// order, and a Go map with them sorted. Bytes, a blob or a handle anywhere
// in it is refused, with its place in the data.
func JSON(v any) ([]byte, error) {
	if err := plain(v, ""); err != nil {
		return nil, err
	}
	data, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		return nil, Errorf(BadInput, "this cannot be written as data: %v", err)
	}
	return data, nil
}

// plain refuses what cannot be written as JSON. at is the place in the
// data, as a JSON pointer.
func plain(v any, at string) error {
	switch v := v.(type) {
	case nil, string, float64, bool:
		return nil
	case *Ordered:
		for k, item := range v.All() {
			if err := plain(item, at+"/"+k); err != nil {
				return err
			}
		}
		return nil
	case map[string]any:
		for k, item := range v {
			if err := plain(item, at+"/"+k); err != nil {
				return err
			}
		}
		return nil
	case []any:
		for i, item := range v {
			if err := plain(item, at+"/"+strconv.Itoa(i)); err != nil {
				return err
			}
		}
		return nil
	}
	place := ""
	if at != "" {
		place = " at " + at
	}
	switch v.(type) {
	case Bytes:
		return Errorf(BadInput, "bytes%s cannot be written as JSON: crypto.encode makes them text", place)
	case *Blob:
		return Errorf(BadInput, "a blob%s cannot be written as JSON: blobs.read gives its contents", place)
	case *Secret:
		return Errorf(BadInput, "a secret%s cannot be written as JSON: a handle can go only where a plugin's page says a secret may", place)
	}
	return Errorf(BadInput, "%s%s cannot be written as JSON", KindOf(v), place)
}

// Leaving gives data as it leaves the job for the store, in an emit, in the
// result or in a blob of data. A blob the job made is sent to the store now,
// and its reference is written in its place; bytes are sent as a blob; text
// is masked.
func (j *Job) Leaving(v any) (any, error) {
	switch v := v.(type) {
	case *Blob:
		ref, err := v.Store(j)
		if err != nil {
			return nil, err
		}
		return ref.Value(), nil
	case *Secret:
		return nil, Errorf(BadInput, "a secret cannot leave a job: a handle can go only into a plugin's call")
	case *Object:
		return nil, Errorf(BadInput, "an object a plugin gives, such as a connection or a parsed page, cannot leave a job: return data read from it")
	case Bytes:
		return j.Leaving(NewBlob(blob.Bytes, v))
	case *Ordered:
		// What leaves for the store is a Go map, written with its keys sorted.
		return j.Leaving(v.Values)
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			w, err := j.Leaving(item)
			if err != nil {
				return nil, err
			}
			out[k] = w
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			w, err := j.Leaving(item)
			if err != nil {
				return nil, err
			}
			out[i] = w
		}
		return out, nil
	case string:
		return j.Mask(v), nil
	}
	return v, nil
}

// TextOf reads a value of a place that takes text or a handle, where a
// script may as well write a number: a number or true or false is given as
// the text it is written as, and text, a handle or null as it is. Anything
// else is refused, naming the place.
func TextOf(v any, place string) (any, error) {
	switch v := v.(type) {
	case float64:
		return strconv.FormatFloat(v+0, 'f', -1, 64), nil
	case bool:
		return strconv.FormatBool(v), nil
	case nil, string, *Secret:
		return v, nil
	}
	return nil, Errorf(BadInput, "%s should be text, a number, true or false, or a secret, and is %s", place, KindOf(v))
}

// Reading gives something a script hands a plugin as contents to be read
// from start to end, with its size and its type. A blob is read a part at
// a time, however large it is, and never held whole.
func (j *Job) Reading(v any) (io.Reader, int64, string, error) {
	if b, ok := v.(*Blob); ok {
		return b.Reader(j), b.Size, b.Type, nil
	}
	data, typ, err := j.Contents(v)
	return bytes.NewReader(data), int64(len(data)), typ, err
}

// Source gives contents to be read at any place in them, with their size:
// a blob where it lies, anything else from memory.
func (j *Job) Source(v any) (io.ReaderAt, int64, error) {
	if b, ok := v.(*Blob); ok {
		return b.Source(j), b.Size, nil
	}
	data, _, err := j.Contents(v)
	return bytes.NewReader(data), int64(len(data)), err
}

// Give hands a script what a plugin produces, in the form the script asked
// for. fill writes it. As a blob it goes into a file in the job's scratch
// directory as it is written, whatever its size, and is sent to the store only
// if it leaves the job. In any other form it is held whole, and one too
// large to hold fails with the advice to ask for a blob.
func (j *Job) Give(form, typ, what string, fill func(w io.Writer) error) (any, error) {
	if form == "blob" {
		file, err := os.CreateTemp(j.Scratch, "blob-*")
		if err != nil {
			return nil, fileError(err, "the job's scratch directory")
		}
		j.OnEnd(func() { _ = file.Close() })
		if err := fill(file); err != nil {
			var known *Error
			if errors.As(err, &known) {
				return nil, err
			}
			return nil, fileError(err, "the job's scratch directory")
		}
		info, err := file.Stat()
		if err != nil {
			return nil, fileError(err, "the job's scratch directory")
		}
		if typ = blob.Media(typ); typ == "" {
			typ = blob.Bytes
		}
		return &Blob{Type: typ, Size: info.Size(), file: file}, nil
	}
	held := &Whole{}
	err := fill(held)
	if held.Over {
		return nil, TooLarge(what)
	}
	if err != nil {
		return nil, err
	}
	return j.As(held.data, form, typ)
}

// TooLarge is the one failure of something too large to hand a script
// whole. It says the way out, which is the same everywhere.
func TooLarge(what string) error {
	return Errorf(BadInput, "%s is larger than %d MiB, too large to hold whole: ask for it as a blob, with { as: \"blob\" }", what, MaxWhole>>20)
}

// Whole keeps what is written to it, up to the most that is held whole.
// Past that it takes no more, and says so.
type Whole struct {
	data []byte
	Over bool
}

func (h *Whole) Write(p []byte) (int, error) {
	if len(h.data)+len(p) > MaxWhole {
		h.Over = true
		return 0, io.ErrShortWrite
	}
	h.data = append(h.data, p...)
	return len(p), nil
}

// Text is what was kept.
func (h *Whole) Text() string { return string(h.data) }

// Draining passes on what a program prints, and never holds the program
// up: once what it writes to takes no more, the rest is let go, and the
// failure kept.
type Draining struct {
	To  io.Writer
	Err error
}

func (d *Draining) Write(p []byte) (int, error) {
	if d.Err == nil {
		_, d.Err = d.To.Write(p)
	}
	return len(p), nil
}

// As gives bytes to a script in the form it asked for: "text", "bytes",
// "json" or "blob". A byte order mark at the start of text or data is
// dropped.
func (j *Job) As(data []byte, form, typ string) (any, error) {
	bom := []byte{0xEF, 0xBB, 0xBF}
	switch form {
	case "text":
		return string(bytes.TrimPrefix(data, bom)), nil
	case "bytes":
		return Bytes(data), nil
	case "blob":
		return NewBlob(typ, data), nil
	case "json":
		v, err := ParseJSON(bytes.TrimPrefix(data, bom))
		if err != nil {
			return nil, Errorf(BadInput, "it is not JSON: %s", strings.TrimPrefix(err.Error(), "jsontext: "))
		}
		return v, nil
	}
	return nil, Errorf(BadInput, "as: is \"text\", \"bytes\", \"json\" or \"blob\", not %q", form)
}

// ParseJSON reads a JSON document of one value, as ReadJSON does.
func ParseJSON(data []byte) (any, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(data))
	v, err := ReadJSON(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.ReadToken(); !errors.Is(err, io.EOF) {
		if err == nil {
			err = errors.New("there is more after the value")
		}
		return nil, err
	}
	return v, nil
}

// ReadJSON reads one JSON value. Each map in it is an Ordered, with its
// keys in the order they were written.
func ReadJSON(dec *jsontext.Decoder) (any, error) {
	switch dec.PeekKind() {
	case '{':
		if _, err := dec.ReadToken(); err != nil {
			return nil, err
		}
		m := NewOrdered()
		for dec.PeekKind() != '}' {
			key, err := dec.ReadToken()
			if err != nil {
				return nil, err
			}
			name := key.String()
			v, err := ReadJSON(dec)
			if err != nil {
				return nil, err
			}
			m.Set(name, v)
		}
		_, err := dec.ReadToken()
		return m, err
	case '[':
		if _, err := dec.ReadToken(); err != nil {
			return nil, err
		}
		list := []any{}
		for dec.PeekKind() != ']' {
			v, err := ReadJSON(dec)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		_, err := dec.ReadToken()
		return list, err
	}
	var v any
	err := json.UnmarshalDecode(dec, &v)
	return v, err
}
