package ui

import "testing"

func TestParseSteps(t *testing.T) {
	trace := "2026-12-04T17:15:59.5Z 00O Running with gitlab-runner\n" +
		"2026-12-04T17:15:59.5Z 00O section_start:100:get_sources\r\x1b[0K\x1b[32;1mFetching changes\x1b[0;m\n" +
		"2026-12-04T17:16:01.0Z 00O section_end:103:get_sources\r\x1b[0K\n" +
		"2026-12-04T17:16:01.1Z 00O+section_start:103:step_script\r\x1b[0K\n" +
		"2026-12-04T17:16:01.2Z 01O hello\n"

	steps := parseSteps([]byte(trace))
	if len(steps) != 3 {
		t.Fatalf("want 3 steps, got %d: %+v", len(steps), steps)
	}
	if steps[0].Name != "" || steps[0].Lines[0].Text != "Running with gitlab-runner" {
		t.Fatalf("preamble: %+v", steps[0])
	}
	if steps[1].Name != "get_sources" || steps[1].Took() != "00:03" || string(ansiHTML(steps[1].Header().Text)) != `<span class="term-fg-green term-bold">Fetching changes</span>` {
		t.Fatalf("get_sources: %+v took=%s", steps[1], steps[1].Took())
	}
	if steps[2].Name != "step_script" || steps[2].Took() != "" || steps[2].Lines[0].Text != "hello" || steps[2].Lines[0].N != 3 || steps[2].Lines[0].Time != "17:16:01" {
		t.Fatalf("running step: %+v", steps[2])
	}
}
