package reports

import (
	"encoding/json"
	"io"
	"sort"
	"strings"
)

// cyclonedxParser reads a CycloneDX JSON SBOM (the artifacts:reports:cyclonedx report) and keeps its licenses.
type cyclonedxParser struct{}

func (cyclonedxParser) Name() string { return "cyclonedx" }

const maxComponents = 1000

type Component struct {
	Name       string   `json:"name"`
	Version    string   `json:"version,omitempty"`
	Purl       string   `json:"purl,omitempty"`
	Licenses   []string `json:"licenses,omitempty"`
	LicenseURL string   `json:"license_url,omitempty"`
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
			Name       json.RawMessage   `json:"name"`
			Version    json.RawMessage   `json:"version"`
			Purl       json.RawMessage   `json:"purl"`
			Licenses   []json.RawMessage `json:"licenses"`
			Components []json.RawMessage `json:"components"`
		}
		if json.Unmarshal(raw, &c) != nil {
			return
		}
		total++
		x := Component{Name: rawStr(c.Name), Version: rawStr(c.Version), Purl: rawStr(c.Purl)}
		seen := map[string]bool{}
		for _, l := range c.Licenses {
			name, url := licenseOf(l)
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			x.Licenses = append(x.Licenses, name)
			counts[name]++
			if x.LicenseURL == "" {
				x.LicenseURL = url
			}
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
		for _, n := range c.Components {
			add(n)
		}
	}

	dec := json.NewDecoder(r)
	if err := expectDelim(dec, '{'); err != nil {
		return nil, err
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
		if err := expectDelim(dec, '['); err != nil {
			return nil, err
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

	sort.SliceStable(some, func(i, j int) bool { return strings.Join(some[i].Licenses, ",") < strings.Join(some[j].Licenses, ",") })
	out := append(none, some...)
	if len(out) > maxComponents {
		out = out[:maxComponents]
	}
	b, err := json.Marshal(struct {
		Total      int            `json:"total"`
		Unlicensed int            `json:"unlicensed"`
		Licenses   map[string]int `json:"licenses"`
		Components []Component    `json:"components"`
	}{total, unlicensed, counts, out})
	if err != nil {
		return nil, err
	}
	var res any
	err = json.Unmarshal(b, &res)
	return res, err
}
