package cli

import (
	"fmt"
	"strings"

	"github.com/zummed/corbie/client"
)

// tested is how the cases of one test file went, or why the file could not
// be read.
type tested struct {
	File    string           `json:"file"`
	Problem string           `json:"problem,omitzero"`
	Cases   []*client.Result `json:"cases,omitzero"`
}

// runTests runs each case of each test file, one after another.
func (e *Env) runTests(files []string) []tested {
	var all []tested
	for _, file := range files {
		t := tested{File: file}
		f, err := client.ReadTests(file)
		if err != nil {
			t.Problem = err.Error()
		}
		for _, c := range casesOf(f) {
			t.Cases = append(t.Cases, f.Run(e.ctx, c, func(role string, err error) { e.Say("%s: %v", role, err) }))
		}
		all = append(all, t)
	}
	return all
}

func casesOf(f *client.TestFile) []*client.Case {
	if f == nil {
		return nil
	}
	return f.Cases
}

// testsText prints each test file, then each of its cases with its outcome
// and why, and how many of the cases run were ok.
func testsText(all []tested) string {
	if len(all) == 0 {
		return ""
	}
	var b strings.Builder
	cases, ok, findings, unread := 0, 0, 0, 0
	for _, t := range all {
		fmt.Fprintf(&b, "%s\n", shown(t.File))
		if t.Problem != "" {
			unread++
			for _, line := range strings.Split(t.Problem, "\n") {
				fmt.Fprintf(&b, "    %s\n", line)
			}
		}
		width := 0
		for _, r := range t.Cases {
			width = max(width, len(r.Case))
		}
		for _, r := range t.Cases {
			cases++
			switch r.Outcome {
			case client.CaseOK:
				ok++
			case client.CaseFinding:
				findings++
			}
			fmt.Fprintf(&b, "  %-*s  %s\n", width, r.Case, r.Outcome)
			for _, why := range r.Why {
				for _, line := range strings.Split(why, "\n") {
					fmt.Fprintf(&b, "    %s\n", line)
				}
			}
		}
	}
	if cases == 0 {
		return b.String()
	}
	fmt.Fprintf(&b, "%d of %d cases ok", ok, cases)
	if findings > 0 {
		fmt.Fprintf(&b, ", %d findings", findings)
	}
	if unread > 0 {
		fmt.Fprintf(&b, ", and %d of the test files cannot be read", unread)
	}
	b.WriteString("\n")
	return b.String()
}

// failing says whether a test file could not be read or a case failed.
func failing(all []tested) bool {
	for _, t := range all {
		if t.Problem != "" {
			return true
		}
		for _, r := range t.Cases {
			if r.Outcome == client.CaseFails {
				return true
			}
		}
	}
	return false
}
