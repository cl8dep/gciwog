package reports

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

const maxRequirements = 500

// requirementsParser reads GitLab's requirements.json: the object {"<iid>": "passed"|"failed", "*": "passed"},
// or a list of objects carrying an id, a status and optionally a title or test.
type requirementsParser struct{ name string }

func (p requirementsParser) Name() string { return p.name }

type Requirement struct {
	ID     string `json:"id"`
	Status string `json:"status"` // passed, failed, unknown
	Title  string `json:"title,omitempty"`
}

// requirementFields are the names of the fields in a list entry.
type requirementFields struct {
	ID          json.RawMessage `json:"id"`
	IID         json.RawMessage `json:"iid"`
	Requirement json.RawMessage `json:"requirement"`
	Status      lenient         `json:"status"`
	Result      lenient         `json:"result"`
	Title       lenient         `json:"title"`
	Test        lenient         `json:"test"`
	Name        lenient         `json:"name"`
}

func scalarText(raw json.RawMessage) string {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // keeps big ids as written instead of 1.2e+06
	if dec.Decode(&v) != nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	}
	return ""
}

func requirementStatus(s string) string {
	switch s = strings.ToLower(strings.TrimSpace(s)); s {
	case "passed", "failed":
		return s
	}
	return "unknown"
}

func (p requirementsParser) Parse(r io.Reader) (any, error) {
	r, err := decompress(r)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(r)
	open, err := dec.Token()
	if err != nil {
		return nil, err
	}
	d, _ := open.(json.Delim)
	if d != '{' && d != '[' {
		return nil, fmt.Errorf("unexpected JSON structure, want an object or a list")
	}
	items := []Requirement{}
	counts := map[string]int{}
	total, allPassed := 0, false
	add := func(x Requirement) {
		if x.ID == "*" {
			allPassed = x.Status == "passed"
			return
		}
		total++
		counts[x.Status]++
		if len(items) < maxRequirements {
			x.ID, x.Title = truncate(x.ID, 120), truncate(x.Title, 300)
			items = append(items, x)
		}
	}
	for i := 0; dec.More(); i++ {
		var key string
		if d == '{' {
			t, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, _ = t.(string)
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		var f requirementFields
		if json.Unmarshal(raw, &f) != nil {
			f = requirementFields{} // a status string or an odd entry
		}
		x := Requirement{ID: key, Title: firstNonEmpty(string(f.Title), firstNonEmpty(string(f.Test), string(f.Name)))}
		x.Status = requirementStatus(firstNonEmpty(scalarText(raw), firstNonEmpty(string(f.Status), string(f.Result))))
		if d == '[' {
			x.ID = firstNonEmpty(scalarText(f.ID), firstNonEmpty(scalarText(f.IID), scalarText(f.Requirement)))
		}
		add(x)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	// "*" marks every open requirement as satisfied, which holds only when no listed one failed or lacks a result.
	allPassed = allPassed && counts["failed"] == 0 && counts["unknown"] == 0
	b, err := json.Marshal(struct {
		Total     int            `json:"total"`
		Counts    map[string]int `json:"counts"`
		AllPassed bool           `json:"all_passed,omitempty"`
		Items     []Requirement  `json:"items"`
	}{total, counts, allPassed, items})
	if err != nil {
		return nil, err
	}
	var out any
	err = json.Unmarshal(b, &out)
	return out, err
}
