package ui

import "testing"

func TestAnsiHTML(t *testing.T) {
	cases := map[string]string{
		"plain <b>":                     "plain &lt;b&gt;",
		"\x1b[32;1mok\x1b[0;m done":     `<span class="term-fg-green term-bold">ok</span> done`,
		"\x1b[0K\x1b[31merr":            `<span class="term-fg-red">err</span>`,
		"\x1b[1mbold\x1b[22m \x1b[91mx": `<span class="term-bold">bold</span> <span class="term-fg-l-red">x</span>`,
	}
	for in, want := range cases {
		if got := string(ansiHTML(in)); got != want {
			t.Errorf("%q:\n got %s\nwant %s", in, got, want)
		}
	}
}
