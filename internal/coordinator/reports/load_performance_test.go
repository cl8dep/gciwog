package reports

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"os"
	"strings"
	"testing"
)

func parseLoad(t *testing.T, in string) (LoadPerformance, error) {
	t.Helper()
	v, err := For("load_performance").Parse(strings.NewReader(in))
	if err != nil {
		return LoadPerformance{}, err
	}
	return v.(LoadPerformance), nil
}

func TestLoadPerformanceFixture(t *testing.T) {
	f, err := os.Open("testdata/k6-summary.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	v, err := For("load_performance").Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	m := v.(LoadPerformance).Metrics
	if m["http_reqs"]["rate"] != 39.8 || m["http_req_duration"]["p(95)"] != 241.9 || m["http_req_failed"]["value"] != 0.0083 {
		t.Errorf("metrics: %v", m)
	}
}

func TestLoadPerformanceNestedValues(t *testing.T) {
	r, err := parseLoad(t, `{"metrics":{"http_reqs":{"type":"counter","values":{"count":5,"rate":1.5}}}}`)
	if err != nil || r.Metrics["http_reqs"]["count"] != 5 {
		t.Errorf("got %v %v", r, err)
	}
}

func TestLoadPerformanceLenient(t *testing.T) {
	r, err := parseLoad(t, `{"metrics":{"a":"x","b":[1],"c":{"avg":"bad","max":3},"d":{"avg":"bad"}}}`)
	if err != nil || len(r.Metrics) != 1 || r.Metrics["c"]["max"] != 3 {
		t.Errorf("got %v %v", r, err)
	}
}

func TestLoadPerformanceInvalid(t *testing.T) {
	for _, in := range []string{``, `[]`, `{}`, `{"metrics":[]}`, `{"metrics":{}}`, `{"metrics":{"a":{}}}`, `not json`} {
		if _, err := parseLoad(t, in); err == nil {
			t.Errorf("%q should fail", in)
		}
	}
}

func TestLoadPerformanceCaps(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"metrics":{`)
	for i := 0; i < maxLoadMetrics+5; i++ {
		fmt.Fprintf(&b, `"m%03d":{`, i)
		for j := 0; j < maxLoadStats+5; j++ {
			fmt.Fprintf(&b, `"s%02d":%d,`, j, j)
		}
		b.WriteString(`"z":1},`)
	}
	fmt.Fprintf(&b, `"%s":{"a":1}}}`, strings.Repeat("n", 500))
	r, err := parseLoad(t, b.String())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Metrics) != maxLoadMetrics || !r.Truncated || len(r.Metrics["m000"]) != maxLoadStats {
		t.Errorf("metrics %d stats %d truncated %v", len(r.Metrics), len(r.Metrics["m000"]), r.Truncated)
	}
}

func TestLoadPerformanceHuge(t *testing.T) {
	in := `{"metrics":{"a":{"x":1}},"pad":"` + strings.Repeat("p", maxLoadInput) + `"}`
	if _, err := parseLoad(t, in); err == nil {
		t.Error("input over the cap should fail, not be read whole")
	}
}

func TestLoadPerformanceGzipBomb(t *testing.T) {
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	w.Write([]byte(`{"metrics":{"a":{"x":1}},"pad":"`))
	w.Write(bytes.Repeat([]byte("p"), 4*maxLoadInput))
	w.Write([]byte(`"}`))
	w.Close()
	if z.Len() > 128<<10 {
		t.Fatalf("test input is not small: %d", z.Len())
	}
	if _, err := For("load_performance").Parse(&z); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("gzip bomb: %v", err)
	}
}

func TestLoadPerformanceKeepsBuiltins(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"metrics":{"http_reqs":{"rate":1},"http_req_duration":{"avg":1}`)
	for i := 0; i < 150; i++ {
		fmt.Fprintf(&b, `,"a%03d":{"x":1}`, i)
	}
	b.WriteString(`}}`)
	r, err := parseLoad(t, b.String())
	if err != nil || len(r.Metrics) != maxLoadMetrics || !r.Truncated || r.Metrics["http_reqs"] == nil || r.Metrics["http_req_duration"] == nil {
		t.Errorf("%d %v %v", len(r.Metrics), r.Truncated, err)
	}
}

func TestLoadPerformanceNameCollision(t *testing.T) {
	long := strings.Repeat("n", maxLoadNameRunes+10)
	r, err := parseLoad(t, fmt.Sprintf(`{"metrics":{"%sA":{"x":1},"%sB":{"x":2}}}`, long, long))
	if err != nil || len(r.Metrics) != 1 || !r.Truncated {
		t.Errorf("%v %v", r, err)
	}
}

func TestLoadPerformanceNullStat(t *testing.T) {
	r, err := parseLoad(t, `{"metrics":{"a":{"avg":null,"max":2}}}`)
	if _, has := r.Metrics["a"]["avg"]; err != nil || has || r.Metrics["a"]["max"] != 2 {
		t.Errorf("%v %v", r, err)
	}
}

func TestLoadPerformanceKeepsBuiltinStats(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"metrics":{"a":{"p(95)":9,"avg":1`)
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&b, `,"a%02d":1`, i)
	}
	b.WriteString(`}}}`)
	r, err := parseLoad(t, b.String())
	if err != nil || len(r.Metrics["a"]) != maxLoadStats || !r.Truncated || r.Metrics["a"]["p(95)"] != 9 || r.Metrics["a"]["avg"] != 1 {
		t.Errorf("%v %v", r, err)
	}
}
