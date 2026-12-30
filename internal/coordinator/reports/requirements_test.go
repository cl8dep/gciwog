package reports

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func parseReq(t *testing.T, in string) map[string]any {
	t.Helper()
	data, err := For("requirements").Parse(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	return data.(map[string]any)
}

func TestRequirementsObject(t *testing.T) {
	m := parseReq(t, `{"1":"passed","2":"failed","3":"maybe","*":"passed"}`)
	items := m["items"].([]any)
	if m["total"] != 3.0 || len(items) != 3 || m["all_passed"] != nil {
		t.Fatalf("got %v", m)
	}
	if c := m["counts"].(map[string]any); c["passed"] != 1.0 || c["failed"] != 1.0 || c["unknown"] != 1.0 {
		t.Errorf("counts %v", c)
	}
}

func TestRequirementsList(t *testing.T) {
	m := parseReq(t, `[{"id":1,"status":"passed","title":"Login"},{"iid":"2","result":"FAILED","test":"t2"},{"requirement":"REQ-3","status":5},"x",7]`)
	items := m["items"].([]any)
	if len(items) != 5 {
		t.Fatalf("got %v", m)
	}
	first := items[0].(map[string]any)
	if first["id"] != "1" || first["status"] != "passed" || first["title"] != "Login" {
		t.Errorf("first %v", first)
	}
	if s := items[1].(map[string]any); s["id"] != "2" || s["status"] != "failed" || s["title"] != "t2" {
		t.Errorf("second %v", s)
	}
	if s := items[2].(map[string]any); s["id"] != "REQ-3" || s["status"] != "unknown" {
		t.Errorf("third %v", s)
	}
}

func TestRequirementsWrongTypesAndEmpty(t *testing.T) {
	if m := parseReq(t, `{}`); m["total"] != 0.0 || len(m["items"].([]any)) != 0 {
		t.Errorf("empty object: %v", m)
	}
	if m := parseReq(t, `[]`); m["total"] != 0.0 {
		t.Errorf("empty list: %v", m)
	}
	if m := parseReq(t, `{"1":{"a":1},"2":null,"3":["x"]}`); m["total"] != 3.0 {
		t.Errorf("odd values: %v", m)
	}
	for _, bad := range []string{`"x"`, `42`, ``, `{"1":`} {
		if _, err := For("requirements").Parse(strings.NewReader(bad)); err == nil {
			t.Errorf("%q should fail", bad)
		}
	}
}

func TestRequirementsCaps(t *testing.T) {
	var b strings.Builder
	b.WriteString("{")
	for i := 1; i <= maxRequirements+50; i++ {
		fmt.Fprintf(&b, `%q:"failed",`, fmt.Sprint(i))
	}
	b.WriteString(`"x":"passed"}`)
	m := parseReq(t, b.String())
	if m["total"] != float64(maxRequirements+51) || len(m["items"].([]any)) != maxRequirements {
		t.Errorf("total %v kept %d", m["total"], len(m["items"].([]any)))
	}
	long := parseReq(t, `[{"id":"`+strings.Repeat("a", 500)+`","status":"passed","title":"`+strings.Repeat("b", 900)+`"}]`)
	it := long["items"].([]any)[0].(map[string]any)
	if len(it["id"].(string)) > 130 || len(it["title"].(string)) > 310 {
		t.Error("fields not clipped")
	}
}

func TestRequirementsBigIDsAndAllPassed(t *testing.T) {
	m := parseReq(t, `[{"id":1234567,"status":"passed"},{"iid":12345678901234567,"status":"passed"}]`)
	items := m["items"].([]any)
	if items[0].(map[string]any)["id"] != "1234567" || items[1].(map[string]any)["id"] != "12345678901234567" {
		t.Errorf("ids %v", items)
	}
	for in, want := range map[string]bool{
		`{"*":"passed"}`: true, `{"*":"passed","1":"passed"}`: true,
		`{"*":"passed","2":"failed"}`: false, `{"*":"passed","2":"x"}`: false, `{"*":"failed"}`: false,
	} {
		if got, _ := parseReq(t, in)["all_passed"].(bool); got != want {
			t.Errorf("%s: all_passed %v, want %v", in, got, want)
		}
	}
}

func TestMergeDeclared(t *testing.T) {
	d, err := ParseDeclared([]byte("- id: 1\n  title: Login\n- id: \"2\"\n  title: Logout\n- id: 3\n  title: Audit\n- title: no id\n"))
	if err != nil || len(d) != 3 {
		t.Fatalf("declared %v %v", d, err)
	}
	out, err := MergeDeclared([]byte(`{"total":2,"counts":{"passed":2},"all_passed":true,"items":[{"id":"1","status":"passed"},{"id":"9","status":"passed"}]}`), d)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	items := m["items"].([]any)
	if m["total"] != 4.0 || len(items) != 4 || m["all_passed"] != nil || m["counts"].(map[string]any)["unknown"] != 2.0 {
		t.Fatalf("got %s", out)
	}
	if first := items[0].(map[string]any); first["title"] != "Login" {
		t.Errorf("title %v", first)
	}
	if last := items[3].(map[string]any); last["id"] != "3" || last["status"] != "unknown" || last["title"] != "Audit" {
		t.Errorf("appended %v", last)
	}
}

func TestParseDeclaredInvalid(t *testing.T) {
	if _, err := ParseDeclared([]byte("id: [")); err == nil {
		t.Error("want an error")
	}
}
