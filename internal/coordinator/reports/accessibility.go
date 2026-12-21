package reports

import (
	"encoding/json"
	"errors"
	"io"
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
	URL    string         `json:"url"`
	Counts map[string]int `json:"counts"`
	Issues []A11yIssue    `json:"issues"`
}

// issueType normalizes pa11y's type, falling back to its typeCode (1 error, 2 warning, 3 notice).
func issueType(t lenient, code json.RawMessage) string {
	switch s := strings.ToLower(string(t)); s {
	case "error", "warning", "notice":
		return s
	}
	switch string(code) {
	case "1":
		return "error"
	case "2":
		return "warning"
	case "3":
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
	total, kept := 0, 0
	counts := map[string]int{}
	pages := []A11yPage{}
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
				pg := A11yPage{URL: truncate(url, 500), Counts: map[string]int{}, Issues: []A11yIssue{}}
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
					pg.Counts[typ]++
					if kept >= maxAccessibilityIssues {
						continue
					}
					kept++
					pg.Issues = append(pg.Issues, A11yIssue{
						Code: truncate(string(v.Code), 300), Type: typ, Message: truncate(string(v.Message), 500),
						Context: truncate(string(v.Context), 300), Selector: truncate(string(v.Selector), 300), Runner: truncate(string(v.Runner), 40),
					})
				}
				if _, err := dec.Token(); err != nil {
					return err
				}
				pages = append(pages, pg)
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
	if err := expectDelim(dec, '{'); err != nil {
		return nil, err
	}
	if err := readURLs(dec, true); err != nil {
		return nil, err
	}
	b, err := json.Marshal(struct {
		Total  int            `json:"total"`
		Counts map[string]int `json:"counts"`
		Pages  []A11yPage     `json:"pages"`
	}{total, counts, pages})
	if err != nil {
		return nil, err
	}
	var res any
	err = json.Unmarshal(b, &res)
	return res, err
}
