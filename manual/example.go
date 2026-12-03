package manual

import (
	"regexp"
	"strings"
)

// An Example is a paragraph of a page set in by four spaces, which is run as
// a test: files, and commands with the lines each prints. A line set in by
// four spaces that carries on a row or an entry set in by less is of no
// example.
type Example struct {
	Line  int      // the page's line it starts on, counted from 1
	Lines []string // its lines without the four spaces, with no blank line at its end
}

// A Part is one file of an example or one command of it.
type Part struct {
	// Named is the line that names a file: "# name.yaml" or "// name.js",
	// which may go on after a colon. A file with no such line has none.
	Named string
	// Command is a line that starts "corbie ", for a part that is one.
	Command string
	// Lines are a file's lines, or the lines set in under a command,
	// which it prints. A blank line is kept, at the end too.
	Lines []string
}

// naming is a line that names a file, the mark it starts with and the name.
var naming = regexp.MustCompile(`^(# |// )([\w./-]+\.[a-z]+)(?::.*)?$`)

// Name gives the name of a file the part's first line names.
func (p Part) Name() (mark, name string) {
	if m := naming.FindStringSubmatch(p.Named); m != nil {
		return m[1], m[2]
	}
	return "", ""
}

// Examples gives the examples of a page, in order.
func (p Page) Examples() []Example {
	var found []Example
	var at *Example
	list := false // the last line was of a list
	for i, line := range strings.Split(p.Text, "\n") {
		switch {
		case strings.TrimSpace(line) == "":
			list = false
			if at != nil {
				at.Lines = append(at.Lines, "")
			}
		case strings.HasPrefix(line, "    ") && !list:
			if at == nil {
				found = append(found, Example{Line: i + 1})
				at = &found[len(found)-1]
			}
			at.Lines = append(at.Lines, line[4:])
		default:
			list = strings.HasPrefix(line, " ")
			at = nil
		}
	}
	for i := range found {
		found[i].Lines = trimEnd(found[i].Lines)
	}
	return found
}

// Parts gives an example's files and commands, in order. A line that names a
// file starts that file, and a command starts with "corbie ". The lines set
// in under a command, blank lines between them too, are what it prints. Any
// other line is of the file above it, or starts a file with no name.
func (e Example) Parts() []Part {
	var parts []Part
	printing := false // the last part is a command, and its lines go on
	for _, line := range e.Lines {
		blank := strings.TrimSpace(line) == ""
		switch {
		case naming.MatchString(line):
			parts, printing = append(parts, Part{Named: line}), false
		case strings.HasPrefix(line, "corbie "):
			parts, printing = append(parts, Part{Command: line}), true
		case printing && (blank || strings.HasPrefix(line, " ")):
			parts[len(parts)-1].Lines = append(parts[len(parts)-1].Lines, line)
		default:
			if len(parts) == 0 || parts[len(parts)-1].Command != "" {
				parts = append(parts, Part{})
			}
			printing = false
			parts[len(parts)-1].Lines = append(parts[len(parts)-1].Lines, line)
		}
	}
	return parts
}

// trimEnd gives lines without the blank lines at their end.
func trimEnd(lines []string) []string {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}
