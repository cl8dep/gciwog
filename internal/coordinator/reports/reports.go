// Package reports parses artifact reports uploaded by gitlab-runner.
package reports

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"encoding/xml"
	"io"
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
	case "dependency_scanning":
		return dependencyScanningParser{}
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
		s := JUnitSuite{Name: xs.Name, Duration: xs.Time}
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

// --- Dependency scanning ---

type dependencyScanningParser struct{}

func (dependencyScanningParser) Name() string { return "dependency_scanning" }

type Vulnerability struct {
	Severity string `json:"severity"`
	Package  string `json:"package"`
	Version  string `json:"version"`
	// CVE is the first CVE identifier, or the first identifier of any type when there is none.
	CVE  string `json:"cve,omitempty"`
	URL  string `json:"url,omitempty"`
	Name string `json:"name,omitempty"`
	File string `json:"file,omitempty"`
}

func (dependencyScanningParser) Parse(r io.Reader) (any, error) {
	r, err := decompress(r)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Vulnerabilities []struct {
			Name     string `json:"name"`
			Severity string `json:"severity"`
			Location struct {
				File       string `json:"file"`
				Dependency struct {
					Package struct {
						Name string `json:"name"`
					} `json:"package"`
					Version string `json:"version"`
				} `json:"dependency"`
			} `json:"location"`
			Identifiers []struct {
				Type  string `json:"type"`
				Name  string `json:"name"`
				Value string `json:"value"`
				URL   string `json:"url"`
			} `json:"identifiers"`
		} `json:"vulnerabilities"`
	}
	if err := json.NewDecoder(r).Decode(&doc); err != nil {
		return nil, err
	}
	out := make([]Vulnerability, 0, len(doc.Vulnerabilities))
	for _, v := range doc.Vulnerabilities {
		o := Vulnerability{
			Severity: v.Severity, Name: v.Name, File: v.Location.File,
			Package: v.Location.Dependency.Package.Name, Version: v.Location.Dependency.Version,
		}
		for i, id := range v.Identifiers {
			if i == 0 || id.Type == "cve" {
				o.CVE, o.URL = firstNonEmpty(id.Name, id.Value), id.URL
			}
			if id.Type == "cve" {
				break
			}
		}
		// The URL comes from the report and ends up in a link, so only web links are kept.
		if !strings.HasPrefix(o.URL, "https://") && !strings.HasPrefix(o.URL, "http://") {
			o.URL = ""
		}
		out = append(out, o)
	}
	return out, nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
