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

type LoadPerformance struct {
	Metrics   map[string]map[string]float64 `json:"metrics"`
	Truncated bool                          `json:"truncated,omitempty"`
}

func (loadPerformanceParser) Parse(r io.Reader) (any, error) {
	r, err := decompress(io.LimitReader(r, maxLoadInput))
	if err != nil {
		return nil, err
	}
	var root struct {
		Metrics map[string]json.RawMessage `json:"metrics"`
	}
	if err := json.NewDecoder(r).Decode(&root); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(root.Metrics))
	for n := range root.Metrics {
		names = append(names, n)
	}
	sort.Strings(names)
	out := LoadPerformance{Metrics: map[string]map[string]float64{}}
	for _, n := range names {
		stats := loadStats(root.Metrics[n])
		if len(stats) == 0 {
			continue
		}
		if len(out.Metrics) == maxLoadMetrics {
			out.Truncated = true
			break
		}
		out.Metrics[truncate(n, maxLoadNameRunes)] = stats
	}
	if len(out.Metrics) == 0 {
		return nil, errors.New("no metrics")
	}
	return out, nil
}

// loadStats takes the numbers of one metric. The summary-export format keeps them flat, handleSummary nests them under "values".
func loadStats(raw json.RawMessage) map[string]float64 {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	var nested map[string]json.RawMessage
	if json.Unmarshal(m["values"], &nested) == nil {
		m = nested
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	stats := map[string]float64{}
	for _, k := range keys {
		var f float64
		if json.Unmarshal(m[k], &f) != nil {
			continue
		}
		if len(stats) == maxLoadStats {
			break
		}
		stats[truncate(k, maxLoadNameRunes)] = f
	}
	return stats
}
