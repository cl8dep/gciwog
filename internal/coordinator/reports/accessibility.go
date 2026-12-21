package reports

import (
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
)

// accessibilityParser reads the pa11y report (artifacts:reports:accessibility): an object keyed by
// URL with a list of issues each, optionally wrapped in a "results" object by pa11y-ci.
type accessibilityParser struct{}

func (accessibilityParser) Name() string { return "accessibility" }

const maxAccessibilityIssues = 500

type A11yIssue struct {
	Code     string `json:"code,omitempty"`
	Type     string `json:"type"`
	Message  string `json:"message"`
	Context  string `json:"context,omitempty"` // an HTML snippet of the scanned page, shown as text only
	Selector string `json:"selector,omitempty"`
	Runner   string `json:"runner,omitempty"`
}

type A11yPage struct {
	URL    string      `json:"url"`
	Issues []A11yIssue `json:"issues"`
}

// issueType normalizes pa11y's type, falling back to its typeCode (1 error, 2 warning, 3 notice).
func issueType(t lenient, code json.RawMessage) string {
	switch s := strings.ToLower(string(t)); s {
	case "error", "warning", "notice":
		return s
	}
	var n float64
	if json.Unmarshal(code, &n) != nil {
		var q string
		if json.Unmarshal(code, &q) != nil {
			return "unknown"
		}
		n, _ = strconv.ParseFloat(strings.TrimSpace(q), 64)
	}
	switch n {
	case 1:
		return "error"
	case 2:
		return "warning"
	case 3:
		return "notice"
	}
	return "unknown"
}

func (accessibilityParser) Parse(r io.Reader) (any, error) {
	r, err := decompress(r)
	if err != nil {
		return nil, err
	}
	type issue struct {
		Code     lenient         `json:"code"`
		Type     lenient         `json:"type"`
		TypeCode json.RawMessage `json:"typeCode"`
		Message  lenient         `json:"message"`
		Context  lenient         `json:"context"`
		Selector lenient         `json:"selector"`
		Runner   lenient         `json:"runner"`
	}
	total := 0
	counts := map[string]int{}
	// Worst issues win the cap: one bucket per type, each filled up to the cap, merged in severity order below.
	type keptIssue struct {
		url   string
		issue A11yIssue
	}
	order := []string{"error", "warning", "notice", "unknown"}
	buckets := map[string][]keptIssue{}
	readIssues := func(dec *json.Decoder, url string) error {
		url = truncate(url, 500)
		for dec.More() {
			var v issue
			if err := dec.Decode(&v); err != nil {
				var typeErr *json.UnmarshalTypeError
				if !errors.As(err, &typeErr) {
					return err
				}
				// An entry that is not an object still counts, as unknown.
				v = issue{}
			}
			typ := issueType(v.Type, v.TypeCode)
			total++
			counts[typ]++
			if len(buckets[typ]) >= maxAccessibilityIssues {
				continue
			}
			buckets[typ] = append(buckets[typ], keptIssue{url, A11yIssue{
				Code: truncate(string(v.Code), 300), Type: typ, Message: truncate(string(v.Message), 500),
				Context: truncate(string(v.Context), 300), Selector: truncate(string(v.Selector), 300), Runner: truncate(string(v.Runner), 40),
			}})
		}
		_, err := dec.Token()
		return err
	}
	var readURLs func(dec *json.Decoder, top bool) error
	readURLs = func(dec *json.Decoder, top bool) error {
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			url, _ := key.(string)
			t, err := dec.Token()
			if err != nil {
				return err
			}
			d, _ := t.(json.Delim)
			switch {
			case d == '[':
				if err := readIssues(dec, url); err != nil {
					return err
				}
			case d == '{' && top && url == "results":
				// pa11y-ci nests the URLs one level down.
				if err := readURLs(dec, false); err != nil {
					return err
				}
			default:
				if err := skipAfter(dec, t); err != nil {
					return err
				}
			}
		}
		_, err := dec.Token()
		return err
	}
	dec := json.NewDecoder(r)
	t, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t {
	case json.Delim('{'):
		if err := readURLs(dec, true); err != nil {
			return nil, err
		}
	case json.Delim('['):
		// pa11y's plain json reporter writes one page's issues as a list.
		if err := readIssues(dec, "(page)"); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("unexpected JSON structure")
	}
	pages := []A11yPage{}
	index := map[string]int{}
	kept := 0
	for _, typ := range order {
		for _, k := range buckets[typ] {
			if kept == maxAccessibilityIssues {
				break
			}
			kept++
			i, ok := index[k.url]
			if !ok {
				i = len(pages)
				index[k.url] = i
				pages = append(pages, A11yPage{URL: k.url, Issues: []A11yIssue{}})
			}
			pages[i].Issues = append(pages[i].Issues, k.issue)
		}
	}
	b, err := json.Marshal(struct {
		Total     int            `json:"total"`
		Counts    map[string]int `json:"counts"`
		Truncated bool           `json:"truncated,omitempty"`
		Pages     []A11yPage     `json:"pages"`
	}{total, counts, total > kept, pages})
	if err != nil {
		return nil, err
	}
	var res any
	err = json.Unmarshal(b, &res)
	return res, err
}
