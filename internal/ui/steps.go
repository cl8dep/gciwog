package ui

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

type line struct {
	N    int
	Time string // hh:mm:ss UTC from the runner's timestamp, if any
	Text string // raw, may hold ANSI colors
}

// step is one section of a job log, delimited by the runner's section_start/section_end
// markers. Lines outside any section form steps without a name.
type step struct {
	Name       string
	Start, End int64
	Lines      []line
}

// Header is the first line of a named section, which GitLab shows as its clickable title.
func (st *step) Header() line {
	if st.Name == "" || len(st.Lines) == 0 {
		return line{Text: st.Name}
	}
	return st.Lines[0]
}

// Body is what folds under the header.
func (st *step) Body() []line {
	if st.Name == "" || len(st.Lines) == 0 {
		return st.Lines
	}
	return st.Lines[1:]
}

func (st *step) Took() string {
	if st.Start == 0 || st.End == 0 {
		return ""
	}
	return clock(time.Duration(st.End-st.Start) * time.Second)
}

var (
	tsPrefix  = regexp.MustCompile(`\d{4}-\d\d-\d\dT(\d\d:\d\d:\d\d)\S*Z \d\d[OE][ +]?`) // runner timestamp and stream prefix
	sectionRe = regexp.MustCompile(`section_(start|end):(\d+):([A-Za-z0-9_.\-]+)(\[[^\]]*\])?`)
	ansiRe    = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
)

// parseSteps splits a raw trace into numbered lines grouped by section.
func parseSteps(trace []byte) []*step {
	var out []*step
	cur := &step{}
	n := 0
	flush := func() {
		if cur.Name != "" || len(cur.Lines) > 0 {
			out = append(out, cur)
		}
	}
	for _, text := range strings.Split(string(trace), "\n") {
		var at string
		if m := tsPrefix.FindStringSubmatch(text); m != nil {
			at = m[1]
		}
		text = tsPrefix.ReplaceAllString(text, "")
		for _, m := range sectionRe.FindAllStringSubmatch(text, -1) {
			ts, _ := strconv.ParseInt(m[2], 10, 64)
			if m[1] == "start" {
				flush()
				cur = &step{Name: m[3], Start: ts}
			} else if m[3] == cur.Name {
				cur.End = ts
				flush()
				cur = &step{}
			}
		}
		text = sectionRe.ReplaceAllString(strings.ReplaceAll(text, "\r", ""), "")
		if strings.TrimSpace(ansiRe.ReplaceAllString(text, "")) != "" {
			n++
			cur.Lines = append(cur.Lines, line{N: n, Time: at, Text: text})
		}
	}
	flush()
	return out
}
