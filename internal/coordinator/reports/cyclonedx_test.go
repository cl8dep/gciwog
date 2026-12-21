package reports_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"

	. "gciwog/internal/coordinator/reports"
)

func gz(s string) io.Reader {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	w.Write([]byte(s))
	w.Close()
	return &b
}

func manyComponents(n int) string {
	var sb strings.Builder
	sb.WriteString(`{"components":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		if i%2 == 0 {
			fmt.Fprintf(&sb, `{"name":"p%d"}`, i)
		} else {
			fmt.Fprintf(&sb, `{"name":"p%d","licenses":[{"license":{"id":"MIT"}}]}`, i)
		}
	}
	sb.WriteString(`]}`)
	return sb.String()
}

type sbom struct {
	Total      int
	Truncated  bool
	Unlicensed int
	Licenses   map[string]int
	Components []struct {
		Name     string
		Licenses []struct{ Name, URL string }
	}
}

func TestCycloneDXParse(t *testing.T) {
	tests := []struct {
		name       string
		in         io.Reader
		total      int
		unlicensed int
		truncated  bool
		kept       int
		licenses   map[string]int
		first      string // first kept component
	}{
		{"license id", strings.NewReader(`{"components":[{"name":"a","licenses":[{"license":{"id":"MIT"}}]}]}`), 1, 0, false, 1, map[string]int{"MIT": 1}, "a"},
		{"name and url", strings.NewReader(`{"components":[{"name":"a","licenses":[{"license":{"name":"EULA","url":"https://e.x"}}]}]}`), 1, 0, false, 1, map[string]int{"EULA": 1}, "a"},
		{"expression", strings.NewReader(`{"components":[{"name":"a","licenses":[{"expression":"MIT OR Apache-2.0"}]}]}`), 1, 0, false, 1, map[string]int{"MIT OR Apache-2.0": 1}, "a"},
		{"nested", strings.NewReader(`{"components":[{"name":"a","components":[{"name":"b","licenses":[{"license":{"id":"ISC"}}]}]}]}`), 2, 1, false, 2, map[string]int{"ISC": 1}, "a"},
		{"missing licenses", strings.NewReader(`{"components":[{"name":"a"}]}`), 1, 1, false, 1, map[string]int{}, "a"},
		{"gzip", gz(`{"components":[{"name":"a","licenses":[{"license":{"id":"MIT"}}]}]}`), 1, 0, false, 1, map[string]int{"MIT": 1}, "a"},
		{"wrong types", strings.NewReader(`{"components":[{"name":42,"version":{},"licenses":"x"},{"name":"b","licenses":[{"license":{"id":7}},5]}]}`), 2, 2, false, 2, map[string]int{}, ""},
		{"null components", strings.NewReader(`{"bomFormat":"CycloneDX","components":null}`), 0, 0, false, 0, map[string]int{}, ""},
		{"no components", strings.NewReader(`{"bomFormat":"CycloneDX"}`), 0, 0, false, 0, map[string]int{}, ""},
		{"concatenated documents", strings.NewReader(`{"components":[{"name":"a"}]} {"components":[{"name":"b","licenses":[{"license":{"id":"MIT"}}]}]}`), 2, 1, false, 2, map[string]int{"MIT": 1}, "a"},
		{"cap", strings.NewReader(manyComponents(2500)), 2500, 1250, true, 1000, map[string]int{"MIT": 1250}, "p0"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := For("cyclonedx").Parse(tc.in)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := json.Marshal(out)
			var r sbom
			json.Unmarshal(b, &r)
			if r.Total != tc.total || r.Unlicensed != tc.unlicensed || r.Truncated != tc.truncated || len(r.Components) != tc.kept {
				t.Errorf("total=%d unlicensed=%d truncated=%v kept=%d, want %d/%d/%v/%d", r.Total, r.Unlicensed, r.Truncated, len(r.Components), tc.total, tc.unlicensed, tc.truncated, tc.kept)
			}
			if fmt.Sprint(r.Licenses) != fmt.Sprint(tc.licenses) {
				t.Errorf("licenses = %v, want %v", r.Licenses, tc.licenses)
			}
			if tc.first != "" && r.Components[0].Name != tc.first {
				t.Errorf("first = %q, want %q", r.Components[0].Name, tc.first)
			}
		})
	}
}

func TestCycloneDXLicenseURLs(t *testing.T) {
	out, err := For("cyclonedx").Parse(strings.NewReader(`{"components":[{"name":"a","licenses":[{"license":{"id":"MIT"}},{"license":{"name":"EULA","url":"https://e.x"}}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	var r sbom
	json.Unmarshal(b, &r)
	l := r.Components[0].Licenses
	if len(l) != 2 || l[0].URL != "" || l[1].URL != "https://e.x" {
		t.Errorf("licenses = %+v", l)
	}
}

func TestCycloneDXMalformed(t *testing.T) {
	for _, in := range []string{`{"components":[{"name":"a"`, `[]`, `{"components":{}}`} {
		if _, err := For("cyclonedx").Parse(strings.NewReader(in)); err == nil {
			t.Errorf("Parse(%q) should fail", in)
		}
	}
}

func TestCycloneDXType(t *testing.T) {
	out, err := For("cyclonedx").Parse(strings.NewReader(`{"components":[{"type":"library","name":"a"},{"type":7,"name":"b"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	var r struct{ Components []struct{ Name, Type string } }
	json.Unmarshal(b, &r)
	if r.Components[0].Type != "library" || r.Components[1].Type != "" {
		t.Errorf("components = %+v", r.Components)
	}
}

func TestCycloneDXEmptyLicenseNamesAreUnlicensed(t *testing.T) {
	out, err := For("cyclonedx").Parse(strings.NewReader(`{"components":[{"name":"a","licenses":[{"license":{"id":""}},{"expression":" "}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	var r sbom
	json.Unmarshal(b, &r)
	if r.Unlicensed != 1 || len(r.Components[0].Licenses) != 0 {
		t.Errorf("unlicensed=%d licenses=%v", r.Unlicensed, r.Components[0].Licenses)
	}
}
