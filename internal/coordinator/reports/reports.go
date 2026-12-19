// Package reports parses artifact reports uploaded by gitlab-runner.
package reports

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"encoding/xml"
	"io"
	"slices"
	"sort"
	"strings"
)

// Parser parses a report artifact and returns a JSON-serializable value.
// Name returns the artifact type name as a compile-time constant (safe for use in file paths).
type Parser interface {
	Parse(r io.Reader) (any, error)
	Name() string
}

// For returns the parser for the given artifact_type, or nil if the type is not a parsed report.
func For(artifactType string) Parser {
	switch artifactType {
	case "junit":
		return junitParser{}
	case "terraform":
		return terraformParser{}
	case "browser_performance", "performance": // "performance" is GitLab's deprecated name
		return performanceParser{artifactType}
	case "container_scanning", "dependency_scanning":
		return vulnerabilityParser{name: artifactType}
	default:
		return nil
	}
}

// --- JUnit ---

type junitParser struct{}

func (junitParser) Name() string { return "junit" }

type JUnitSuite struct {
	Name     string      `json:"name"`
	Total    int         `json:"total"`
	Passed   int         `json:"passed"`
	Failed   int         `json:"failed"`
	Skipped  int         `json:"skipped"`
	Errors   int         `json:"errors"`
	Duration float64     `json:"duration"`
	Cases    []JUnitCase `json:"cases"`
}

type JUnitCase struct {
	Suite     string  `json:"suite"`
	Name      string  `json:"name"`
	Classname string  `json:"classname,omitempty"`
	Duration  float64 `json:"duration"`
	Status    string  `json:"status"` // passed, failed, skipped, error
	Message   string  `json:"message,omitempty"`
}

// decompress transparently handles gzip-compressed reports (gitlab-runner compresses report artifacts).
func decompress(r io.Reader) (io.Reader, error) {
	buf := make([]byte, 2)
	n, err := io.ReadFull(r, buf)
	if err != nil && n == 0 {
		return nil, err
	}
	combined := io.MultiReader(bytes.NewReader(buf[:n]), r)
	if n == 2 && buf[0] == 0x1f && buf[1] == 0x8b {
		return gzip.NewReader(combined)
	}
	return combined, nil
}

func (junitParser) Parse(r io.Reader) (any, error) {
	r, err := decompress(r)
	if err != nil {
		return nil, err
	}
	type xmlCase struct {
		Name      string  `xml:"name,attr"`
		Classname string  `xml:"classname,attr"`
		Time      float64 `xml:"time,attr"`
		Failure   *struct {
			Message string `xml:"message,attr"`
			Body    string `xml:",chardata"`
		} `xml:"failure"`
		Error *struct {
			Message string `xml:"message,attr"`
			Body    string `xml:",chardata"`
		} `xml:"error"`
		Skipped *struct {
			Message string `xml:"message,attr"`
		} `xml:"skipped"`
	}
	type xmlSuite struct {
		Name  string    `xml:"name,attr"`
		Time  float64   `xml:"time,attr"`
		Cases []xmlCase `xml:"testcase"`
	}
	type xmlSuites struct {
		Suites []xmlSuite `xml:"testsuite"`
	}

	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}

	// Accept both <testsuites> wrapper and bare <testsuite>.
	var root xmlSuites
	if err := xml.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	if len(root.Suites) == 0 {
		var single xmlSuite
		if err := xml.Unmarshal(raw, &single); err != nil {
			return nil, err
		}
		root.Suites = []xmlSuite{single}
	}

	var suites []JUnitSuite
	for _, xs := range root.Suites {
		s := JUnitSuite{Name: xs.Name, Duration: xs.Time, Cases: []JUnitCase{}}
		for _, xc := range xs.Cases {
			c := JUnitCase{Suite: xs.Name, Name: xc.Name, Classname: xc.Classname, Duration: xc.Time}
			switch {
			case xc.Failure != nil:
				c.Status = "failed"
				c.Message = firstNonEmpty(xc.Failure.Message, xc.Failure.Body)
			case xc.Error != nil:
				c.Status = "error"
				c.Message = firstNonEmpty(xc.Error.Message, xc.Error.Body)
			case xc.Skipped != nil:
				c.Status = "skipped"
				c.Message = xc.Skipped.Message
			default:
				c.Status = "passed"
			}
			s.Cases = append(s.Cases, c)
			s.Total++
			switch c.Status {
			case "passed":
				s.Passed++
			case "failed":
				s.Failed++
			case "skipped":
				s.Skipped++
			case "error":
				s.Errors++
			}
		}
		suites = append(suites, s)
	}

	// Wrap in a JSON-round-trippable map so the API can return it as-is.
	b, err := json.Marshal(suites)
	if err != nil {
		return nil, err
	}
	var out any
	err = json.Unmarshal(b, &out)
	return out, err
}

// --- Terraform ---

type terraformParser struct{}

func (terraformParser) Name() string { return "terraform" }

func (terraformParser) Parse(r io.Reader) (any, error) {
	r, err := decompress(r)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.NewDecoder(r).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// --- Browser performance ---

// performanceParser keeps the type it was asked for: the artifact is stored on disk under that name.
type performanceParser struct{ name string }

func (p performanceParser) Name() string { return p.name }

type PerformanceMetric struct {
	Name  string `json:"name"`
	Value any    `json:"value"` // a number, or a string such as "779.9" for the transfer size
	// DesiredSize is "larger" or "smaller": which direction is better.
	DesiredSize string `json:"desiredSize,omitempty"`
}

type PerformanceSubject struct {
	Subject string              `json:"subject"`
	Metrics []PerformanceMetric `json:"metrics"`
}

// Parse reads the report written by GitLab's sitespeed.io plugin: a list of subjects, each with named metrics.
func (performanceParser) Parse(r io.Reader) (any, error) {
	r, err := decompress(r)
	if err != nil {
		return nil, err
	}
	var subjects []PerformanceSubject
	if err := json.NewDecoder(r).Decode(&subjects); err != nil {
		return nil, err
	}
	return subjects, nil
}

// --- Container and dependency scanning ---

// Both report types share GitLab's vulnerability schema; they differ in location.image and location.file.
type vulnerabilityParser struct{ name string }

func (p vulnerabilityParser) Name() string { return p.name }

const maxVulnerabilities = 500

var severityOrder = []string{"critical", "high", "medium", "low", "info", "unknown"}

type Vulnerability struct {
	Severity    string       `json:"severity"`
	Name        string       `json:"name"`
	CVE         string       `json:"cve,omitempty"`
	Package     string       `json:"package,omitempty"`
	Version     string       `json:"version,omitempty"`
	Image       string       `json:"image,omitempty"`
	File        string       `json:"file,omitempty"`
	Description string       `json:"description,omitempty"`
	Solution    string       `json:"solution,omitempty"`
	Identifiers []Identifier `json:"identifiers,omitempty"`
	Links       []Link       `json:"links,omitempty"`
}

type Identifier struct {
	Type  string `json:"type"`
	Name  string `json:"name,omitempty"`
	Value string `json:"value"`
	URL   string `json:"url,omitempty"`
}

type Link struct {
	Name string `json:"name,omitempty"`
	URL  string `json:"url"`
}

func (vulnerabilityParser) Parse(r io.Reader) (any, error) {
	r, err := decompress(r)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Vulnerabilities []struct {
			Name        string       `json:"name"`
			Description string       `json:"description"`
			Severity    string       `json:"severity"`
			Solution    string       `json:"solution"`
			Identifiers []Identifier `json:"identifiers"`
			Links       []Link       `json:"links"`
			Location    struct {
				Image      string `json:"image"`
				File       string `json:"file"`
				Dependency struct {
					Package struct {
						Name string `json:"name"`
					} `json:"package"`
					Version string `json:"version"`
				} `json:"dependency"`
			} `json:"location"`
		} `json:"vulnerabilities"`
	}
	if err := json.NewDecoder(r).Decode(&doc); err != nil {
		return nil, err
	}
	out := make([]Vulnerability, 0, len(doc.Vulnerabilities))
	for _, v := range doc.Vulnerabilities {
		x := Vulnerability{
			Severity: v.Severity, Name: v.Name, Description: v.Description, Solution: v.Solution, Identifiers: v.Identifiers, Links: v.Links, Image: v.Location.Image, File: v.Location.File,
			Package: v.Location.Dependency.Package.Name, Version: v.Location.Dependency.Version,
		}
		if x.Name == "" { // name is optional in the schema and trivy omits it
			x.Name = truncate(firstLine(v.Description), 120)
		}
		for _, id := range v.Identifiers {
			if id.Type == "cve" {
				x.CVE = id.Value
				break
			}
		}
		if x.Name == "" {
			x.Name = firstNonEmpty(x.CVE, x.Package)
		}
		out = append(out, x)
	}
	// Keep only the worst findings: scans can have tens of thousands, the raw artifact keeps them all.
	counts := map[string]int{}
	for _, v := range out {
		counts[strings.ToLower(v.Severity)]++
	}
	rank := func(sev string) int {
		if i := slices.Index(severityOrder, strings.ToLower(sev)); i >= 0 {
			return i
		}
		return len(severityOrder)
	}
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i].Severity) < rank(out[j].Severity) })
	total := len(out)
	if len(out) > maxVulnerabilities {
		out = out[:maxVulnerabilities]
	}
	// Round-trip through JSON so the API returns it as-is, like the other parsers.
	b, err := json.Marshal(struct {
		Total           int             `json:"total"`
		Counts          map[string]int  `json:"counts"`
		Vulnerabilities []Vulnerability `json:"vulnerabilities"`
	}{total, counts, out})
	if err != nil {
		return nil, err
	}
	var res any
	err = json.Unmarshal(b, &res)
	return res, err
}

func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
