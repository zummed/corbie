package plugin

import (
	"encoding/base64"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

// Masks are the forms a job's secrets' values can leave in: the value as
// it is and in the usual encodings, and each form noted since. A text is
// masked by replacing each form with the secret's name. It catches
// accidents, such as a server that echoes a header.
type Masks struct {
	mu    sync.Mutex
	forms []maskForm // longest first
}

// maskForm is one form a secret's value can leave in.
type maskForm struct{ text, name string }

// shortSecret is the length below which a value is searched for only as
// it is: its encoded forms are a few letters that turn up in ordinary text.
const shortSecret = 8

// leastSecret is the length below which a value is not searched for at
// all: one or two characters turn up in every text, and replacing them
// spoils what the script reads.
const leastSecret = 3

// NewMasks gives the forms of the secrets' values, by name.
func NewMasks(secrets map[string]string) *Masks {
	var forms []maskForm
	add := func(name, text string) {
		if text != "" {
			forms = append(forms, maskForm{text, name})
		}
	}
	for name, value := range secrets {
		if len(value) < leastSecret {
			continue
		}
		add(name, value)
		if len(value) < shortSecret {
			continue
		}
		add(name, url.QueryEscape(value))
		add(name, url.PathEscape(value))
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
			add(name, enc.EncodeToString([]byte(value)))
		}
		if escaped, err := inJSON(value); err == nil {
			add(name, escaped)
		}
		// Each line of a value of several lines.
		if lines := strings.Split(value, "\n"); len(lines) > 1 {
			for _, line := range lines {
				if len(strings.TrimSpace(line)) >= shortSecret {
					add(name, strings.TrimSpace(line))
				}
			}
		}
	}
	sort.Slice(forms, func(a, b int) bool { return len(forms[a].text) > len(forms[b].text) })
	return &Masks{forms: forms}
}

// Note adds a form to search for: a text an encoding wrote with the
// secrets named in it. It says whether the form is new.
func (m *Masks) Note(form, names string) bool {
	if len(form) < shortSecret {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if slices.ContainsFunc(m.forms, func(f maskForm) bool { return f.text == form }) {
		return false
	}
	m.forms = append(slices.Clone(m.forms), maskForm{form, names})
	sort.SliceStable(m.forms, func(a, b int) bool { return len(m.forms[a].text) > len(m.forms[b].text) })
	return true
}

// Mask replaces each form in a text with the name of its secret.
func (m *Masks) Mask(text string) string {
	// The longest form is replaced first: a shorter one found inside a
	// longer one would leave the rest of the value showing.
	for _, f := range m.all() {
		if strings.Contains(text, f.text) {
			text = strings.ReplaceAll(text, f.text, "[secret "+f.name+"]")
		}
	}
	return text
}

// longest gives the length of the longest form, or 0.
func (m *Masks) longest() int {
	if forms := m.all(); len(forms) > 0 {
		return len(forms[0].text)
	}
	return 0
}

func (m *Masks) all() []maskForm {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.forms
}

// masking gives the forms of the job's secrets.
func (j *Job) masking() *Masks {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.masks == nil {
		j.masks = NewMasks(j.Secrets)
	}
	return j.masks
}

// Note has a text searched for like the other forms a secret's value
// leaves in. A form that was not known is passed on to Noted.
func (j *Job) Note(form, names string) {
	if j.masking().Note(form, names) && j.Noted != nil {
		j.Noted(form, names)
	}
}

// Mask takes every secret's value out of a text that is going back to the
// script, or out of the job.
func (j *Job) Mask(text string) string {
	return j.masking().Mask(text)
}

// Telling gives a way to emit a text under a name as it arrives, a piece
// at a time. The pieces are searched for secrets across their joins: the
// end of what has arrived is held back until enough has followed to know
// it is not the start of a value.
func (j *Job) Telling(name string) *Told {
	return &Told{job: j, name: name}
}

// Told is a text being emitted as it arrives.
type Told struct {
	job  *Job
	name string
	held string // what has arrived and not gone out
}

// Add takes the next piece, and emits what can no longer be part of a
// value: all but the end, as long as the longest form less one.
func (t *Told) Add(piece string) error {
	masks := t.job.masking()
	t.held = masks.Mask(t.held + piece)
	cut := len(t.held)
	if longest := masks.longest(); longest > 0 {
		cut -= longest - 1
	}
	for cut > 0 && cut < len(t.held) && !utf8.RuneStart(t.held[cut]) {
		cut--
	}
	if cut <= 0 {
		return nil
	}
	text := t.held[:cut]
	t.held = t.held[cut:]
	return t.emit(text)
}

// End emits what was held back: nothing more is coming.
func (t *Told) End() error {
	text := t.held
	t.held = ""
	return t.emit(text)
}

func (t *Told) emit(text string) error {
	if text == "" || t.job.Channel == nil {
		return nil
	}
	return t.job.Channel.Emit(t.name, text)
}

// Emit sends a named value up from the job, as Leaving gives it: a text is
// masked, and so is each text in a map[string]any or a []any, at any depth.
// A map's keys and a value of any other type go as they are. A job with no
// channel emits nothing.
func (j *Job) Emit(name string, data any) error {
	if j.Channel == nil {
		return nil
	}
	data, err := j.Leaving(data)
	if err != nil {
		return err
	}
	return j.Channel.Emit(name, data)
}

// Quote gives a text for an error: masked, its spaces collapsed, and at
// most 400 bytes of it, from its start or, with end, from its end, cut
// between characters. It is masked first: a value cut in two is no longer
// found.
func (j *Job) Quote(text string, end bool) string {
	text = strings.Join(strings.Fields(j.Mask(text)), " ")
	if len(text) <= 400 {
		return text
	}
	if end {
		cut := len(text) - 400
		for cut < len(text) && !utf8.RuneStart(text[cut]) {
			cut++
		}
		return "…" + text[cut:]
	}
	cut := 400
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}
