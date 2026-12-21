package reports

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func a11y(t *testing.T, in string) map[string]any {
	t.Helper()
	data, err := For("accessibility").Parse(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	return data.(map[string]any)
}

func TestAccessibilityParser(t *testing.T) {
	f, err := os.Open("testdata/gl-accessibility.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data, err := For("accessibility").Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	r := data.(map[string]any)
	counts := r["counts"].(map[string]any)
	pages := r["pages"].([]any)
	if r["total"] != float64(3) || counts["error"] != float64(1) || counts["warning"] != float64(1) || counts["notice"] != float64(1) || len(pages) != 2 {
		t.Fatalf("unexpected: %v", r)
	}
	first := pages[0].(map[string]any)["issues"].([]any)[0].(map[string]any)
	if first["selector"] != "#header > img" || first["type"] != "error" || first["runner"] != "htmlcs" {
		t.Errorf("first issue: %v", first)
	}
}

func TestAccessibilityResultsWrapperAndTypeCode(t *testing.T) {
	r := a11y(t, `{"total":2,"errors":1,"results":{"http://a/":[{"typeCode":1,"message":"m"},{"typeCode":9}]}}`)
	counts := r["counts"].(map[string]any)
	if r["total"] != float64(2) || counts["error"] != float64(1) || counts["unknown"] != float64(1) || len(r["pages"].([]any)) != 1 {
		t.Errorf("unexpected: %v", r)
	}
}

func TestAccessibilityLenient(t *testing.T) {
	r := a11y(t, `{"http://a/":[{"type":5,"message":["x"],"selector":{}},"oops",{"type":"ERROR","message":"ok"}],"http://b/":"not a list","http://c/":[]}`)
	counts := r["counts"].(map[string]any)
	if r["total"] != float64(3) || counts["unknown"] != float64(2) || counts["error"] != float64(1) || len(r["pages"].([]any)) != 1 {
		t.Errorf("unexpected: %v", r)
	}
}

func TestAccessibilityEmptyAndInvalid(t *testing.T) {
	r := a11y(t, `{}`)
	if r["total"] != float64(0) || len(r["pages"].([]any)) != 0 {
		t.Errorf("unexpected: %v", r)
	}
	if _, err := For("accessibility").Parse(strings.NewReader(`1`)); err == nil {
		t.Error("a scalar at the top should fail")
	}
}

func TestAccessibilityCapsAndClips(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"http://a/":[`)
	for i := range maxAccessibilityIssues + 50 {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"type":"error","message":%q,"context":%q}`, "m", strings.Repeat("x", 5000))
	}
	b.WriteString(`]}`)
	r := a11y(t, b.String())
	pg := r["pages"].([]any)[0].(map[string]any)
	issues := pg["issues"].([]any)
	if r["total"] != float64(maxAccessibilityIssues+50) || len(issues) != maxAccessibilityIssues {
		t.Fatalf("total %v kept %d", r["total"], len(issues))
	}
	if n := len(issues[0].(map[string]any)["context"].(string)); n > 310 {
		t.Errorf("context not clipped: %d", n)
	}
	if _, err := json.Marshal(r); err != nil {
		t.Fatal(err)
	}
}

func TestAccessibilityTypeCodeForms(t *testing.T) {
	r := a11y(t, `{"http://a/":[{"typeCode":"1"},{"typeCode":2.0},{"typeCode":" 3 "},{"typeCode":"x"}]}`)
	c := r["counts"].(map[string]any)
	if c["error"] != float64(1) || c["warning"] != float64(1) || c["notice"] != float64(1) || c["unknown"] != float64(1) {
		t.Errorf("unexpected: %v", c)
	}
}

func TestAccessibilityTopLevelList(t *testing.T) {
	r := a11y(t, `[{"type":"error","message":"m"},{"type":"notice"}]`)
	pages := r["pages"].([]any)
	if r["total"] != float64(2) || len(pages) != 1 || pages[0].(map[string]any)["url"] != "(page)" {
		t.Errorf("unexpected: %v", r)
	}
}

func TestAccessibilityResultsKey(t *testing.T) {
	r := a11y(t, `{"results":[{"type":"error"}],"http://a/":[{"type":"notice"}]}`)
	if r["total"] != float64(2) || len(r["pages"].([]any)) != 2 || r["pages"].([]any)[0].(map[string]any)["url"] != "results" {
		t.Errorf("results as a URL: %v", r)
	}
	r = a11y(t, `{"results":{"http://a/":[{"type":"error"}]}}`)
	if r["total"] != float64(1) || r["pages"].([]any)[0].(map[string]any)["url"] != "http://a/" {
		t.Errorf("results as a wrapper: %v", r)
	}
}

func TestAccessibilityBoundsPages(t *testing.T) {
	var b strings.Builder
	b.WriteString("{")
	for i := range maxAccessibilityIssues + 100 {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `"http://a/%d":[{"type":"error"}],"http://e/%d":[]`, i, i)
	}
	b.WriteString("}")
	r := a11y(t, b.String())
	if r["truncated"] != true || len(r["pages"].([]any)) != maxAccessibilityIssues {
		t.Errorf("pages %d truncated %v", len(r["pages"].([]any)), r["truncated"])
	}
}

func TestAccessibilityKeepsWorstFirst(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"http://a/":[`)
	for i := range 600 {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"type":"notice","message":"n"}`)
	}
	b.WriteString(`],"http://b/":[` + strings.Repeat(`{"type":"error","message":"e"},`, 4) + `{"type":"error","message":"e"}]}`)
	r := a11y(t, b.String())
	pages := r["pages"].([]any)
	if r["truncated"] != true || len(pages) != 2 {
		t.Fatalf("unexpected: %v", r)
	}
	errs := 0
	for _, p := range pages {
		for _, i := range p.(map[string]any)["issues"].([]any) {
			if i.(map[string]any)["type"] == "error" {
				errs++
			}
		}
	}
	if errs != 5 {
		t.Errorf("kept %d errors, want 5", errs)
	}
}
