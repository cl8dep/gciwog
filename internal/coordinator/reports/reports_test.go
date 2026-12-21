package reports_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	. "gciwog/internal/coordinator/reports"
)

const sampleJUnit = `<?xml version="1.0"?>
<testsuites>
  <testsuite name="pkg/api" time="1.23">
    <testcase name="TestGetJob" classname="api" time="0.5"/>
    <testcase name="TestListJobs" classname="api" time="0.4">
      <failure message="want 200, got 500">details here</failure>
    </testcase>
    <testcase name="TestCancel" classname="api" time="0.1">
      <skipped message="not implemented"/>
    </testcase>
  </testsuite>
</testsuites>`

func TestJUnitParser(t *testing.T) {
	p := For("junit")
	if p == nil {
		t.Fatal("For(junit) returned nil")
	}
	data, err := p.Parse(strings.NewReader(sampleJUnit))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(data)
	var suites []map[string]any
	if err := json.Unmarshal(b, &suites); err != nil {
		t.Fatal(err)
	}
	if len(suites) != 1 {
		t.Fatalf("want 1 suite, got %d", len(suites))
	}
	s := suites[0]
	if s["name"] != "pkg/api" {
		t.Errorf("suite name: %v", s["name"])
	}
	cases := s["cases"].([]any)
	if len(cases) != 3 {
		t.Fatalf("want 3 cases, got %d", len(cases))
	}
	c0 := cases[0].(map[string]any)
	if c0["status"] != "passed" {
		t.Errorf("case 0 status: %v", c0["status"])
	}
	c1 := cases[1].(map[string]any)
	if c1["status"] != "failed" {
		t.Errorf("case 1 status: %v", c1["status"])
	}
	if c1["message"] != "want 200, got 500" {
		t.Errorf("case 1 message: %v", c1["message"])
	}
	c2 := cases[2].(map[string]any)
	if c2["status"] != "skipped" {
		t.Errorf("case 2 status: %v", c2["status"])
	}
}

func TestPerformanceParser(t *testing.T) {
	in := `[{"subject":"/","metrics":[{"name":"Total Score","value":72,"desiredSize":"larger"},{"name":"Transfer Size (KB)","value":"779.9","desiredSize":"smaller"}]}]`
	for _, typ := range []string{"browser_performance", "performance"} {
		p := For(typ)
		if p == nil || p.Name() != typ {
			t.Fatalf("For(%q) = %v", typ, p)
		}
		data, err := p.Parse(strings.NewReader(in))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(data)
		if string(b) != in {
			t.Errorf("%s: got %s", typ, b)
		}
		if _, err := p.Parse(strings.NewReader(`{"not":"a list"}`)); err == nil {
			t.Error("an object instead of a list should fail")
		}
	}
	if For("load_performance") != nil {
		t.Error("load_performance is a different report")
	}
}

func TestForUnknown(t *testing.T) {
	if For("archive") != nil {
		t.Error("archive should not have a parser")
	}
}

func TestParserNames(t *testing.T) {
	for _, name := range []string{"junit", "terraform", "browser_performance", "performance", "container_scanning", "dependency_scanning", "secret_detection", "sast", "dast", "cyclonedx", "requirements", "requirements_v2"} {
		p := For(name)
		if p == nil {
			t.Fatalf("For(%q) returned nil", name)
		}
		if p.Name() != name {
			t.Errorf("Name() = %q, want %q", p.Name(), name)
		}
	}
}

func TestTerraformParser(t *testing.T) {
	p := For("terraform")
	if p == nil {
		t.Fatal("For(terraform) returned nil")
	}

	input := `{"format_version":"1.2","resource_changes":[{"address":"aws_s3_bucket.b","type":"aws_s3_bucket","change":{"actions":["create"]}}]}`
	data, err := p.Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	m, ok := data.(map[string]any)
	if !ok {
		t.Fatalf("expected map, got %T", data)
	}
	if m["format_version"] != "1.2" {
		t.Errorf("format_version: %v", m["format_version"])
	}
}

func TestContainerScanningParser(t *testing.T) {
	input := `{"version":"15.0.0","vulnerabilities":[{"name":"openssl: overflow","description":"bad","severity":"High",
"solution":"upgrade","links":[{"name":"adv","url":"https://x.test/a"}],
"identifiers":[{"type":"cwe","name":"CWE-787","value":"787","url":"https://cwe.test/787"},{"type":"cve","value":"CVE-2024-0001"}],
"location":{"image":"alpine:3.18","dependency":{"package":{"name":"openssl"},"version":"3.1.0"}}}]}`
	data, err := For("container_scanning").Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	vs := data.(map[string]any)["vulnerabilities"].([]any)
	if len(vs) != 1 {
		t.Fatalf("want 1 vulnerability, got %d", len(vs))
	}
	v := vs[0].(map[string]any)
	if ids := v["identifiers"].([]any); len(ids) != 2 || ids[0].(map[string]any)["url"] != "https://cwe.test/787" {
		t.Errorf("identifiers = %v", ids)
	}
	if ls := v["links"].([]any); len(ls) != 1 || ls[0].(map[string]any)["url"] != "https://x.test/a" {
		t.Errorf("links = %v", ls)
	}
	for k, want := range map[string]string{"solution": "upgrade", "description": "bad", "severity": "High", "cve": "CVE-2024-0001", "package": "openssl", "version": "3.1.0", "image": "alpine:3.18"} {
		if v[k] != want {
			t.Errorf("%s = %v, want %s", k, v[k], want)
		}
	}
}

func TestContainerScanningEmpty(t *testing.T) {
	data, err := For("container_scanning").Parse(strings.NewReader(`{"vulnerabilities":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if vs := data.(map[string]any)["vulnerabilities"].([]any); len(vs) != 0 {
		t.Errorf("want none, got %v", vs)
	}
}

func TestContainerScanningNameFallback(t *testing.T) {
	input := `{"vulnerabilities":[{"severity":"Low","description":"\n  first line\nsecond"}]}`
	data, err := For("container_scanning").Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if got := data.(map[string]any)["vulnerabilities"].([]any)[0].(map[string]any)["name"]; got != "first line" {
		t.Errorf("name = %v", got)
	}
}

func TestContainerScanningCap(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"vulnerabilities":[`)
	for i := 0; i < 600; i++ {
		sev := "Low"
		if i >= 598 {
			sev = "Critical"
		}
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"severity":"` + sev + `","name":"v"}`)
	}
	b.WriteString("]}")
	data, err := For("container_scanning").Parse(strings.NewReader(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	m := data.(map[string]any)
	vs := m["vulnerabilities"].([]any)
	if len(vs) != 500 || m["total"] != float64(600) {
		t.Fatalf("got %d shown of %v", len(vs), m["total"])
	}
	if vs[0].(map[string]any)["severity"] != "Critical" {
		t.Errorf("worst findings must come first")
	}
	counts := m["counts"].(map[string]any)
	if counts["critical"] != float64(2) || counts["low"] != float64(598) {
		t.Errorf("counts = %v", counts)
	}
}

func TestJUnitEmptySuiteHasNoNullCases(t *testing.T) {
	data, err := For("junit").Parse(strings.NewReader(`<testsuites><testsuite name="pkg/none" time="0"/></testsuites>`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(data)
	if !strings.Contains(string(b), `"cases":[]`) {
		t.Fatalf("want empty cases array, got %s", b)
	}
}

func TestContainerScanningNameFallsBackToCVEThenPackage(t *testing.T) {
	input := `{"vulnerabilities":[
{"severity":"Low","identifiers":[{"type":"cve","value":"CVE-1"}],"location":{"dependency":{"package":{"name":"pkg"}}}},
{"severity":"Low","location":{"dependency":{"package":{"name":"pkg"}}}}]}`
	data, err := For("container_scanning").Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	vs := data.(map[string]any)["vulnerabilities"].([]any)
	if vs[0].(map[string]any)["name"] != "CVE-1" || vs[1].(map[string]any)["name"] != "pkg" {
		t.Errorf("names = %v, %v", vs[0], vs[1])
	}
}

func TestDependencyScanningParser(t *testing.T) {
	input := `{"version":"15.0.7","dependency_files":[{"path":"package-lock.json","package_manager":"npm","dependencies":[]}],
"vulnerabilities":[{"id":"abc","name":"Prototype pollution in lodash","severity":"High","solution":"Upgrade to 4.17.21",
"identifiers":[{"type":"gemnasium","name":"Gemnasium-1","value":"1","url":"https://gemnasium.test/1"},{"type":"cve","name":"CVE-2021-23337","value":"CVE-2021-23337"}],
"links":[{"url":"https://nvd.test/CVE-2021-23337"}],
"location":{"file":"package-lock.json","dependency":{"package":{"name":"lodash"},"version":"4.17.0","direct":true}}}]}`
	data, err := For("dependency_scanning").Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	m := data.(map[string]any)
	if m["total"] != float64(1) || m["counts"].(map[string]any)["high"] != float64(1) {
		t.Errorf("total/counts = %v %v", m["total"], m["counts"])
	}
	v := m["vulnerabilities"].([]any)[0].(map[string]any)
	for k, want := range map[string]string{"name": "Prototype pollution in lodash", "cve": "CVE-2021-23337", "package": "lodash", "version": "4.17.0", "file": "package-lock.json", "solution": "Upgrade to 4.17.21"} {
		if v[k] != want {
			t.Errorf("%s = %v, want %s", k, v[k], want)
		}
	}
	if v["image"] != nil {
		t.Errorf("image = %v, want none", v["image"])
	}
}

func TestVulnerabilityParserSkipsOtherKeysAndRejectsBadJSON(t *testing.T) {
	input := `{"scan":{"a":[1,{"b":null}]},"vulnerabilities":[{"name":"x","severity":"Low"}],"dependency_files":[{"path":"a","dependencies":[{"package":{"name":"p"}}]}],"remediations":[]}`
	data, err := For("dependency_scanning").Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if n := len(data.(map[string]any)["vulnerabilities"].([]any)); n != 1 {
		t.Errorf("want 1 finding, got %d", n)
	}
	for _, bad := range []string{``, `[]`, `{"vulnerabilities":[{"name":`, `{"vulnerabilities":{}}`} {
		if _, err := For("dependency_scanning").Parse(strings.NewReader(bad)); err == nil {
			t.Errorf("%q should fail", bad)
		}
	}
}

const sampleCobertura = `<?xml version="1.0"?>
<coverage line-rate="0.6" branch-rate="0.5" lines-covered="3" lines-valid="5" branches-covered="1" branches-valid="2" version="1.9">
  <packages>
    <package name="app">
      <classes>
        <class name="app.Main" filename="app/main.go" line-rate="1">
          <methods><method name="run"><lines><line number="1" hits="1"/></lines></method></methods>
          <lines><line number="1" hits="1"/><line number="2" hits="4"/></lines>
        </class>
        <class name="app.Util" filename="app/util.go" line-rate="0.33">
          <lines><line number="1" hits="1"/><line number="2" hits="0"/><line number="3" hits="0"/></lines>
        </class>
      </classes>
    </package>
  </packages>
</coverage>`

const sampleJaCoCo = `<?xml version="1.0"?>
<report name="demo">
  <package name="com/acme">
    <class name="com/acme/A"><method name="m" desc="()V"><counter type="LINE" missed="9" covered="9"/></method></class>
    <sourcefile name="A.java">
      <line nr="1" mi="0" ci="3" mb="0" cb="0"/>
      <counter type="LINE" missed="1" covered="3"/>
      <counter type="BRANCH" missed="2" covered="2"/>
    </sourcefile>
    <sourcefile name="B.java"><counter type="LINE" missed="0" covered="4"/></sourcefile>
    <counter type="LINE" missed="1" covered="7"/>
  </package>
  <counter type="BRANCH" missed="2" covered="2"/>
  <counter type="LINE" missed="1" covered="7"/>
</report>`

func parseCoverage(t *testing.T, typ, in string) *Coverage {
	t.Helper()
	data, err := For(typ).Parse(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	return data.(*Coverage)
}

func TestCoberturaParser(t *testing.T) {
	c := parseCoverage(t, "cobertura", sampleCobertura)
	if c.LinesCovered != 3 || c.LinesValid != 5 || c.FilesTotal != 2 || c.BranchesCovered != 1 || c.BranchesValid != 2 {
		t.Errorf("totals: %+v", c)
	}
	if len(c.Files) != 2 || c.Files[0].Path != "app/util.go" || c.Files[0].Covered != 1 || c.Files[0].Valid != 3 {
		t.Errorf("files must be lowest coverage first and ignore method lines: %+v", c.Files)
	}
}

func TestJaCoCoParser(t *testing.T) {
	c := parseCoverage(t, "jacoco", sampleJaCoCo)
	if c.LinesCovered != 7 || c.LinesValid != 8 || c.FilesTotal != 2 || c.BranchesCovered != 2 || c.BranchesValid != 4 {
		t.Errorf("totals: %+v", c)
	}
	if c.Files[0].Path != "com/acme/A.java" || c.Files[0].Covered != 3 || c.Files[0].Valid != 4 {
		t.Errorf("files: %+v", c.Files)
	}
}

func TestCoverageParserRejectsBadInput(t *testing.T) {
	for _, tc := range []struct{ typ, in string }{
		{"cobertura", "<coverage><packages>"},
		{"cobertura", ""},
		{"cobertura", sampleJaCoCo},
		{"jacoco", sampleCobertura},
	} {
		if _, err := For(tc.typ).Parse(strings.NewReader(tc.in)); err == nil {
			t.Errorf("%s accepted %.30q", tc.typ, tc.in)
		}
	}
}

func TestCoverageParserCapsFilesButNotTotals(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<coverage><packages><package><classes>`)
	for i := range 600 {
		fmt.Fprintf(&b, `<class filename="f%03d.go"><lines><line number="1" hits="%d"/><line number="2" hits="1"/></lines></class>`, i, i%2)
	}
	b.WriteString(`</classes></package></packages></coverage>`)
	c := parseCoverage(t, "cobertura", b.String())
	if len(c.Files) != 500 || c.FilesTotal != 600 || c.LinesValid != 1200 || c.LinesCovered != 900 {
		t.Errorf("cap: %d files, %+v", len(c.Files), c)
	}
	if c.Files[0].Covered != 1 {
		t.Errorf("the capped list must keep the least covered: %+v", c.Files[0])
	}
}

func TestCoberturaInnerClassesShareTheirFileLines(t *testing.T) {
	c := parseCoverage(t, "cobertura", `<coverage><packages><package><classes>
<class name="Outer" filename="Outer.java"><lines><line number="1" hits="0"/><line number="2" hits="1"/></lines></class>
<class name="Outer$Inner" filename="Outer.java"><lines><line number="1" hits="3"/></lines></class>
<class name="Nameless"><lines><line number="1" hits="1"/></lines></class>
</classes></package></packages></coverage>`)
	if c.LinesValid != 2 || c.LinesCovered != 2 || len(c.Files) != 1 || c.Files[0].Valid != 2 {
		t.Errorf("shared lines counted once, covered if any class hit them: %+v", c)
	}
}

func TestSecretDetectionKeepsOnlySafeFields(t *testing.T) {
	input := `{"vulnerabilities":[{"name":"Token","severity":"High","solution":"rotate FAKE-SOL-1","message":"FAKE-MSG-2",
"links":[{"name":"FAKE-LINKNAME-3","url":"https://x.test/FAKE-LINK-4"}],
"identifiers":[{"type":"gitleaks_rule_id","name":"FAKE-IDNAME-5","value":"rule-1","url":"https://x.test/FAKE-IDURL-6"},{"type":"cve","value":"CVE-1"}],
"location":{"file":"a.txt","start_line":2,"dependency":{"package":{"name":"FAKE-PKG-7"},"version":"FAKE-VER-8"}}},
{"severity":"Low","identifiers":[{"type":"cve","value":"CVE-2"}],"location":{"dependency":{"package":{"name":"FAKE-PKG-7"}}}}]}`
	data, err := For("secret_detection").Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(data)
	for _, leak := range []string{"FAKE-"} {
		if strings.Contains(string(b), leak) {
			t.Errorf("output leaks %q: %s", leak, b)
		}
	}
	vs := data.(map[string]any)["vulnerabilities"].([]any)
	if vs[1].(map[string]any)["name"] != "Secret" || !strings.Contains(string(b), "rule-1") {
		t.Errorf("unexpected output: %s", b)
	}
}

func TestVulnerabilityParserErrorDoesNotEchoInput(t *testing.T) {
	_, err := For("secret_detection").Parse(strings.NewReader(`"FAKE-TOP-SECRET-9"`))
	if err == nil || strings.Contains(err.Error(), "FAKE-TOP-SECRET-9") {
		t.Errorf("error = %v", err)
	}
}

func TestVulnerabilityParserToleratesBadLocationTypes(t *testing.T) {
	input := `{"vulnerabilities":[{"name":"a","severity":"Low","location":{"file":"f","start_line":1.5,"commit":"abc"}},
{"name":"b","severity":"Low","location":{"file":"f","start_line":"7","commit":{"sha":"abc"}}}]}`
	data, err := For("secret_detection").Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	vs := data.(map[string]any)["vulnerabilities"].([]any)
	if len(vs) != 2 || vs[0].(map[string]any)["line"] != nil || vs[1].(map[string]any)["commit"] != "abc" {
		t.Errorf("unexpected: %v", vs)
	}
}

func parseFixture(t *testing.T, typ, input string) map[string]any {
	t.Helper()
	data, err := For(typ).Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	return data.(map[string]any)
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSASTParser(t *testing.T) {
	out := parseFixture(t, "sast", fixture(t, "gl-sast-report.json"))
	vs := out["vulnerabilities"].([]any)
	if out["total"] != float64(2) || out["scanner"] != "Semgrep" || out["scanned_resources"] != nil || len(vs) != 2 {
		t.Fatalf("report: %v", out)
	}
	if vs[0].(map[string]any)["name"] != "SQL injection" {
		t.Errorf("critical first, message as the name: %v", vs[0])
	}
	m := vs[1].(map[string]any)
	if m["file"] != "src/main/App.java" || m["line"] != float64(12) || m["end_line"] != float64(14) || m["class"] != "com.example.App" || m["method"] != "hash" || len(m["identifiers"].([]any)) != 3 || len(m["links"].([]any)) != 2 {
		t.Errorf("finding: %v", m)
	}
}

func TestSASTToleratesWrongTypes(t *testing.T) {
	out := parseFixture(t, "sast", `{"vulnerabilities":[{"name":7,"severity":["x"],"description":{},"identifiers":"cwe","links":3,
"location":{"file":9,"start_line":"1","end_line":null,"class":[],"method":true}},{"name":"ok","severity":"High","location":{"file":"a.go","start_line":4}}],"scan":{"scanner":"x","scanned_resources":5}}`)
	vs := out["vulnerabilities"].([]any)
	if out["total"] != float64(2) || len(vs) != 2 || vs[0].(map[string]any)["name"] != "ok" || vs[0].(map[string]any)["line"] != float64(4) {
		t.Errorf("unexpected: %v", out)
	}
}

func TestSASTSeverityOrderAndCap(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"vulnerabilities":[{"name":"weird","severity":"Bogus"},{"name":"u","severity":"Unknown"}`)
	for i := 0; i < 600; i++ {
		b.WriteString(`,{"name":"low","severity":"Low"}`)
	}
	b.WriteString(`,{"name":"crit","severity":"Critical"}]}`)
	out := parseFixture(t, "sast", b.String())
	vs := out["vulnerabilities"].([]any)
	if out["total"] != float64(603) || len(vs) != 500 || vs[0].(map[string]any)["name"] != "crit" {
		t.Errorf("total %v kept %d first %v", out["total"], len(vs), vs[0])
	}
	b.Reset()
	b.WriteString(`{"vulnerabilities":[{"name":"weird","severity":"Bogus"},{"name":"u","severity":"Unknown"},{"name":"h","severity":"High"}]}`)
	vs = parseFixture(t, "sast", b.String())["vulnerabilities"].([]any)
	if vs[0].(map[string]any)["name"] != "h" || vs[2].(map[string]any)["name"] != "weird" {
		t.Errorf("unknown severities last: %v", vs)
	}
}

func TestDASTParserKeepsNoRequestData(t *testing.T) {
	data, err := For("dast").Parse(strings.NewReader(fixture(t, "gl-dast-report.json")))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(data)
	for _, leak := range []string{"FAKE-", "Authorization", "Bearer", "headers", "body", "Set-Cookie", "evidence"} {
		if strings.Contains(string(b), leak) {
			t.Errorf("output leaks %q: %s", leak, b)
		}
	}
	out := data.(map[string]any)
	if out["scanned_resources"] != float64(3) || out["scanner"] != "ZAProxy" || out["total"] != float64(2) {
		t.Errorf("report: %s", b)
	}
	vs := out["vulnerabilities"].([]any)
	m := vs[1].(map[string]any)
	if m["http_method"] != "GET" || m["path"] != "/login" || m["param"] != "session" || m["host"] != "https://app.test:8443" || m["name"] != "Cookie without HttpOnly flag" {
		t.Errorf("finding: %v", m)
	}
	if vs[0].(map[string]any)["http_method"] != "POST" {
		t.Errorf("high first: %v", vs[0])
	}
}

func TestDASTClipsLongEvidenceAndNames(t *testing.T) {
	long := strings.Repeat("A", 500)
	out := parseFixture(t, "dast", `{"vulnerabilities":[{"name":"`+long+`","severity":"Low","evidence":{"summary":"`+long+`"},"location":{"param":"`+long+`","path":"/`+long+`"}}],"scan":{}}`)
	b, _ := json.Marshal(out)
	if len(b) > 1000 || out["scanned_resources"] != float64(0) {
		t.Errorf("not clipped (%d bytes): %s", len(b), b)
	}
}

func TestDASTHostnameRedaction(t *testing.T) {
	for in, want := range map[string]string{
		"user:FAKE-PASS@app.test":        "app.test",
		"app.test:8443/reset/FAKE-TOKEN": "app.test:8443",
		"https://u:FAKE-P@h/x?q=FAKE":    "https://h",
		"//u:FAKE-P@h":                   "h",
		"app.test":                       "app.test",
		"[::1]:8080":                     "[::1]:8080",
		"https://a.test:443#FAKE-FRAG":   "https://a.test:443",
		"weird host FAKE-W":              "",
		"user:FAKE-PASS":                 "",
	} {
		out := parseFixture(t, "dast", `{"vulnerabilities":[{"name":"n","severity":"Low","location":{"hostname":"`+in+`","path":"/"}}]}`)
		b, _ := json.Marshal(out)
		if strings.Contains(string(b), "FAKE") {
			t.Errorf("%q leaks: %s", in, b)
		}
		got, _ := out["vulnerabilities"].([]any)[0].(map[string]any)["host"].(string)
		if got != want {
			t.Errorf("%q: host %q, want %q", in, got, want)
		}
	}
}

func TestDASTStreamsLargeScan(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"scan":{"scanner":{"name":"ZAP"},"scanned_resources":[`)
	for i := 0; i < 100000; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"method":"GET","url":"https://a.test/x","type":"url"}`)
	}
	b.WriteString(`]},"vulnerabilities":[{"name":"n","severity":"Low"}]}`)
	out := parseFixture(t, "dast", b.String())
	if out["scanned_resources"] != float64(100000) || out["scanner"] != "ZAP" || out["total"] != float64(1) {
		t.Errorf("report: %v", out)
	}
}

func TestSASTClipsLongValues(t *testing.T) {
	long := strings.Repeat("B", 5000)
	out := parseFixture(t, "sast", `{"vulnerabilities":[{"name":"n","severity":"Low","identifiers":[{"type":"cve","name":"`+long+`","value":"`+long+`","url":"`+long+`"}],
"links":[{"name":"`+long+`","url":"`+long+`"}],"location":{"file":"`+long+`"}}]}`)
	b, _ := json.Marshal(out)
	if len(b) > 3000 {
		t.Errorf("not clipped (%d bytes)", len(b))
	}
}

func TestVulnerabilityParserToleratesOddEntries(t *testing.T) {
	for _, typ := range []string{"sast", "dast"} {
		out := parseFixture(t, typ, `{"vulnerabilities":["str",7,null,[1],{"name":"a","severity":"High","location":"src/a.go"},{"name":"b","severity":"Low","location":[1]}],"scan":"x"}`)
		vs := out["vulnerabilities"].([]any)
		if out["total"] != float64(6) || out["counts"].(map[string]any)["unknown"] != float64(3) || len(vs) != 3 {
			t.Errorf("%s: %v", typ, out)
		}
	}
}
