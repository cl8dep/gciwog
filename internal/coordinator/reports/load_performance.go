package reports

import (
	"encoding/json"
	"errors"
	"io"
	"sort"
)

// loadPerformanceParser reads a k6 summary (--summary-export, or handleSummary's JSON) and keeps the numeric stats of each metric.
type loadPerformanceParser struct{}

func (loadPerformanceParser) Name() string { return "load_performance" }

const (
	maxLoadMetrics   = 100
	maxLoadStats     = 20
	maxLoadInput     = 8 << 20
	maxLoadNameRunes = 100
)

var builtinLoad = map[string]bool{"http_reqs": true, "http_req_failed": true, "http_req_duration": true, "http_req_waiting": true, "checks": true, "iterations": true, "vus": true, "vus_max": true}

type LoadPerformance struct {
	Metrics   map[string]map[string]float64 `json:"metrics"`
	Truncated bool                          `json:"truncated,omitempty"`
}

func (loadPerformanceParser) Parse(r io.Reader) (any, error) {
	r, err := decompress(r)
	if err != nil {
		return nil, err
	}
	// The cap goes after decompress so a small gzip bomb cannot expand past it.
	raw, err := io.ReadAll(io.LimitReader(r, maxLoadInput+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxLoadInput {
		return nil, errors.New("report too large")
	}
	var root struct {
		Metrics map[string]json.RawMessage `json:"metrics"`
	}
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(root.Metrics))
	for n := range root.Metrics {
		names = append(names, n)
	}
	// The metrics the UI reads come first so the cap cannot drop them.
	sort.Slice(names, func(i, j int) bool {
		bi, bj := builtinLoad[names[i]], builtinLoad[names[j]]
		return bi != bj && bi || bi == bj && names[i] < names[j]
	})
	out := LoadPerformance{Metrics: map[string]map[string]float64{}}
	for _, n := range names {
		stats, capped := loadStats(root.Metrics[n])
		out.Truncated = out.Truncated || capped
		if len(stats) == 0 {
			continue
		}
		key := truncate(n, maxLoadNameRunes)
		_, dup := out.Metrics[key]
		if dup || len(out.Metrics) == maxLoadMetrics {
			out.Truncated = true
			continue
		}
		out.Metrics[key] = stats
	}
	if len(out.Metrics) == 0 {
		return nil, errors.New("no metrics")
	}
	return out, nil
}

var builtinStats = map[string]bool{"avg": true, "min": true, "med": true, "max": true, "p(90)": true, "p(95)": true, "count": true, "rate": true, "value": true, "passes": true, "fails": true}

// loadStats takes the numbers of one metric. The summary-export format keeps them flat, handleSummary nests them under "values".
// The second result is true when the stat cap dropped some.
func loadStats(raw json.RawMessage) (map[string]float64, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil, false
	}
	var nested map[string]json.RawMessage
	if json.Unmarshal(m["values"], &nested) == nil {
		m = nested
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	// The stats the UI reads come first so the cap cannot drop them.
	sort.Slice(keys, func(i, j int) bool {
		bi, bj := builtinStats[keys[i]], builtinStats[keys[j]]
		return bi != bj && bi || bi == bj && keys[i] < keys[j]
	})
	stats := map[string]float64{}
	capped := false
	for _, k := range keys {
		var f *float64 // null is not a measurement
		if json.Unmarshal(m[k], &f) != nil || f == nil {
			continue
		}
		key := truncate(k, maxLoadNameRunes)
		if _, dup := stats[key]; dup || len(stats) == maxLoadStats {
			capped = true
			continue
		}
		stats[key] = *f
	}
	return stats, capped
}
