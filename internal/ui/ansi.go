package ui

import (
	"html"
	"html/template"
	"strconv"
	"strings"
)

var termColors = []string{"black", "red", "green", "yellow", "blue", "magenta", "cyan", "white"}

// termFg maps an SGR foreground code to GitLab's xterm classes.
func termFg(n int) string {
	if n >= 90 {
		return "term-fg-l-" + termColors[n-90]
	}
	return "term-fg-" + termColors[n-30]
}

// ansiHTML renders text with ANSI SGR colors as escaped HTML spans.
// Other escape sequences are dropped.
func ansiHTML(s string) template.HTML {
	var b strings.Builder
	fg, bold, open := 0, false, false
	last := 0
	for _, m := range ansiRe.FindAllStringIndex(s, -1) {
		b.WriteString(html.EscapeString(s[last:m[0]]))
		last = m[1]
		seq := s[m[0]:m[1]]
		if !strings.HasSuffix(seq, "m") {
			continue
		}
		for _, c := range strings.Split(seq[2:len(seq)-1], ";") {
			n, _ := strconv.Atoi(c) // empty means 0, a reset
			switch {
			case n == 0:
				fg, bold = 0, false
			case n == 1:
				bold = true
			case n == 22:
				bold = false
			case n == 39:
				fg = 0
			case n >= 30 && n <= 37, n >= 90 && n <= 97:
				fg = n
			}
		}
		if open {
			b.WriteString("</span>")
			open = false
		}
		if fg != 0 || bold {
			cls := []string{}
			if fg != 0 {
				cls = append(cls, termFg(fg))
			}
			if bold {
				cls = append(cls, "term-bold")
			}
			b.WriteString(`<span class="` + strings.Join(cls, " ") + `">`)
			open = true
		}
	}
	b.WriteString(html.EscapeString(s[last:]))
	if open {
		b.WriteString("</span>")
	}
	return template.HTML(b.String())
}
