package reports

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// cyclonedxParser reads a CycloneDX JSON SBOM (the artifacts:reports:cyclonedx report) and keeps its licenses.
type cyclonedxParser struct{}

func (cyclonedxParser) Name() string { return "cyclonedx" }

const maxComponents = 1000

type License struct {
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

type Component struct {
	Name     string    `json:"name"`
	Type     string    `json:"type,omitempty"`
	Version  string    `json:"version,omitempty"`
	Purl     string    `json:"purl,omitempty"`
	Licenses []License `json:"licenses,omitempty"`
}

// rawStr returns the value when it is a JSON string and "" for anything else, so one odd field cannot fail the report.
func rawStr(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

// licenseOf reads one licenses[] entry: {license:{id|name,url}}, {expression} or a bare string.
func licenseOf(raw json.RawMessage) (name, url string) {
	if s := rawStr(raw); s != "" {
		return s, ""
	}
	var e struct {
		License    json.RawMessage `json:"license"`
		Expression json.RawMessage `json:"expression"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return "", ""
	}
	if s := rawStr(e.Expression); s != "" {
		return s, ""
	}
	if s := rawStr(e.License); s != "" {
		return s, ""
	}
	var l struct {
		ID   json.RawMessage `json:"id"`
		Name json.RawMessage `json:"name"`
		URL  json.RawMessage `json:"url"`
	}
	if json.Unmarshal(e.License, &l) != nil {
		return "", ""
	}
	return firstNonEmpty(rawStr(l.ID), rawStr(l.Name)), rawStr(l.URL)
}

func licenseKey(c Component) string {
	n := make([]string, len(c.Licenses))
	for i, l := range c.Licenses {
		n[i] = l.Name
	}
	return strings.Join(n, ",")
}

func (cyclonedxParser) Parse(r io.Reader) (any, error) {
	r, err := decompress(r)
	if err != nil {
		return nil, err
	}
	total, unlicensed := 0, 0
	counts := map[string]int{}
	var none, some []Component

	var add func(raw json.RawMessage)
	add = func(raw json.RawMessage) {
		var c struct {
			Name       json.RawMessage `json:"name"`
			Type       json.RawMessage `json:"type"`
			Version    json.RawMessage `json:"version"`
			Purl       json.RawMessage `json:"purl"`
			Licenses   json.RawMessage `json:"licenses"`
			Components json.RawMessage `json:"components"`
		}
		if json.Unmarshal(raw, &c) != nil {
			return
		}
		total++
		x := Component{Name: rawStr(c.Name), Type: rawStr(c.Type), Version: rawStr(c.Version), Purl: rawStr(c.Purl)}
		// A wrongly typed licenses or components value counts as absent.
		var lics, kids []json.RawMessage
		json.Unmarshal(c.Licenses, &lics)
		json.Unmarshal(c.Components, &kids)
		seen := map[string]bool{}
		for _, l := range lics {
			name, url := licenseOf(l)
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			x.Licenses = append(x.Licenses, License{name, url})
			counts[name]++
		}
		switch {
		case len(x.Licenses) == 0:
			unlicensed++
			if len(none) < maxComponents {
				none = append(none, x)
			}
		case len(some) < maxComponents:
			some = append(some, x)
		}
		for _, n := range kids {
			add(n)
		}
	}

	// gitlab-runner joins the files a cyclonedx glob matches into one stream, so read documents until EOF.
	dec := json.NewDecoder(r)
	for {
		t, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if d, ok := t.(json.Delim); !ok || d != '{' {
			return nil, fmt.Errorf("unexpected JSON structure, want {")
		}
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return nil, err
			}
			if key != "components" {
				if err := skipValue(dec); err != nil {
					return nil, err
				}
				continue
			}
			t, err := dec.Token()
			if err != nil {
				return nil, err
			}
			if t == nil { // "components": null
				continue
			}
			if d, ok := t.(json.Delim); !ok || d != '[' {
				return nil, fmt.Errorf("unexpected JSON structure, want [")
			}
			for dec.More() {
				var raw json.RawMessage
				if err := dec.Decode(&raw); err != nil {
					return nil, err
				}
				add(raw)
			}
			if err := expectDelim(dec, ']'); err != nil {
				return nil, err
			}
		}
		if err := expectDelim(dec, '}'); err != nil {
			return nil, err
		}
	}

	sort.SliceStable(some, func(i, j int) bool { return licenseKey(some[i]) < licenseKey(some[j]) })
	out := append(none, some...)
	if len(out) > maxComponents {
		out = out[:maxComponents]
	}
	b, err := json.Marshal(struct {
		Total      int            `json:"total"`
		Truncated  bool           `json:"truncated"`
		Unlicensed int            `json:"unlicensed"`
		Licenses   map[string]int `json:"licenses"`
		Components []Component    `json:"components"`
	}{total, total > len(out), unlicensed, counts, out})
	if err != nil {
		return nil, err
	}
	var res any
	err = json.Unmarshal(b, &res)
	return res, err
}
