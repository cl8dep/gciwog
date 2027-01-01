// Package reports parses artifact reports uploaded by gitlab-runner.
package reports

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync/atomic"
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
	case "container_scanning", "dependency_scanning", "secret_detection", "sast", "dast":
		return vulnerabilityParser{name: artifactType}
	case "cobertura", "jacoco":
		return coverageParser{artifactType}
	case "cyclonedx":
		return cyclonedxParser{}
	case "load_performance":
		return loadPerformanceParser{}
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

// maxDecompressed caps what a gzip report may expand to (all members), so a small upload cannot exhaust memory.
// Plain reports are already bounded by the artifact upload limit. Atomic so tests can lower it safely.
var maxDecompressed atomic.Int64

func init() { maxDecompressed.Store(32 << 20) }

var ErrTooLarge = errors.New("report too large")

type cappedReader struct {
	r    io.Reader
	left int64
}

func (c *cappedReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		var one [1]byte
		for range 100 {
			n, err := c.r.Read(one[:])
			if n > 0 {
				return 0, ErrTooLarge
			}
			if err != nil {
				return 0, err
			}
		}
		return 0, io.ErrNoProgress
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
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
		zr, err := gzip.NewReader(combined)
		if err != nil {
			return nil, err
		}
		return &cappedReader{zr, maxDecompressed.Load()}, nil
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

// --- Container, dependency scanning, secret detection, SAST and DAST ---

// These report types share GitLab's vulnerability schema; they differ in location.
// DAST findings keep only method, path without its query, param and host, never evidence:
// the request and response data in them can hold cookies and tokens.
// Secret detection findings never keep description or raw_source_code_extract, which can hold the secret itself.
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
	Line        int          `json:"line,omitempty"`
	EndLine     int          `json:"end_line,omitempty"`
	Class       string       `json:"class,omitempty"`
	Method      string       `json:"method,omitempty"`
	Host        string       `json:"host,omitempty"`
	HTTPMethod  string       `json:"http_method,omitempty"`
	Path        string       `json:"path,omitempty"`
	Param       string       `json:"param,omitempty"`
	Commit      string       `json:"commit,omitempty"`
	Description string       `json:"description,omitempty"`
	Solution    string       `json:"solution,omitempty"`
	Identifiers []Identifier `json:"identifiers,omitempty"`
	Links       []Link       `json:"links,omitempty"`
}

// lenient reads a JSON string and leaves any other type empty, so one odd field cannot fail the report.
type lenient string

func (l *lenient) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*l = lenient(s)
	}
	return nil
}

// lenientList decodes a list and drops it when it has the wrong type.
type lenientList[T any] []T

func (l *lenientList[T]) UnmarshalJSON(b []byte) error {
	var v []T
	if json.Unmarshal(b, &v) == nil {
		*l = v
	}
	return nil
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

// location drops itself when it is not an object, so one odd finding cannot fail the report.
type location struct {
	Image      lenient         `json:"image"`
	File       lenient         `json:"file"`
	StartLine  json.RawMessage `json:"start_line"`
	EndLine    json.RawMessage `json:"end_line"`
	Class      lenient         `json:"class"`
	Method     lenient         `json:"method"`
	Hostname   lenient         `json:"hostname"`
	Path       lenient         `json:"path"`
	Param      lenient         `json:"param"`
	Commit     json.RawMessage `json:"commit"`
	Dependency struct {
		Package struct {
			Name lenient `json:"name"`
		} `json:"package"`
		Version lenient `json:"version"`
	} `json:"dependency"`
}

func (l *location) UnmarshalJSON(b []byte) error {
	type plain location
	var v plain
	if json.Unmarshal(b, &v) == nil {
		*l = location(v)
	}
	return nil
}

func (p vulnerabilityParser) Parse(r io.Reader) (any, error) {
	r, err := decompress(r)
	if err != nil {
		return nil, err
	}
	type finding struct {
		Name        lenient                 `json:"name"`
		Message     lenient                 `json:"message"`
		Description lenient                 `json:"description"`
		Severity    lenient                 `json:"severity"`
		Solution    lenient                 `json:"solution"`
		Identifiers lenientList[Identifier] `json:"identifiers"`
		Links       lenientList[Link]       `json:"links"`
		Location    location                `json:"location"`
	}
	rank := func(sev string) int {
		if i := slices.Index(severityOrder, strings.ToLower(sev)); i >= 0 {
			return i
		}
		return len(severityOrder)
	}
	// Scans can have tens of thousands of findings and the raw artifact keeps them all, so
	// stream them: count every one, keep at most the cap per severity, and the worst ones win below.
	counts := map[string]int{}
	total, scanned := 0, 0
	scanner := ""
	buckets := make([][]Vulnerability, len(severityOrder)+1)
	dec := json.NewDecoder(r)
	if err := expectDelim(dec, '{'); err != nil {
		return nil, err
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if key == "scan" {
			if scanner, scanned, err = readScan(dec); err != nil {
				return nil, err
			}
			continue
		}
		if key != "vulnerabilities" {
			if err := skipValue(dec); err != nil {
				return nil, err
			}
			continue
		}
		if err := expectDelim(dec, '['); err != nil {
			return nil, err
		}
		for dec.More() {
			var v finding
			if err := dec.Decode(&v); err != nil {
				var typeErr *json.UnmarshalTypeError
				if !errors.As(err, &typeErr) {
					return nil, err
				}
				// An entry that is not an object still counts, as unknown.
				total++
				counts["unknown"]++
				continue
			}
			total++
			sev := string(v.Severity)
			counts[strings.ToLower(sev)]++
			k := rank(sev)
			if len(buckets[k]) >= maxVulnerabilities {
				continue
			}
			x := Vulnerability{
				Severity: sev, Name: string(v.Name), Description: string(v.Description), Solution: string(v.Solution), Identifiers: v.Identifiers, Links: v.Links, Image: string(v.Location.Image), File: string(v.Location.File), Line: intOrZero(v.Location.StartLine), Commit: commitSha(v.Location.Commit),
				Package: string(v.Location.Dependency.Package.Name), Version: string(v.Location.Dependency.Version),
			}
			switch p.name {
			case "secret_detection":
				// Anything but the name, severity and location may carry the secret.
				x = Vulnerability{Severity: x.Severity, Name: x.Name, File: x.File, Line: x.Line, Commit: x.Commit}
				for _, id := range v.Identifiers {
					x.Identifiers = append(x.Identifiers, Identifier{Type: id.Type, Value: id.Value})
				}
				if x.Name == "" {
					x.Name = "Secret"
				}
				buckets[k] = append(buckets[k], x)
				continue
			case "sast":
				x = Vulnerability{
					Severity: sev, Name: truncate(firstNonEmpty(x.Name, string(v.Message)), 200), File: truncate(x.File, 300), Line: x.Line, EndLine: intOrZero(v.Location.EndLine),
					Class: truncate(string(v.Location.Class), 200), Method: truncate(string(v.Location.Method), 200),
					Description: truncate(x.Description, maxText), Solution: truncate(x.Solution, maxText), Identifiers: clipIdentifiers(x.Identifiers), Links: clipLinks(x.Links),
				}
			case "dast":
				x = dastFinding(x, v.Location.Hostname, v.Location.Path, v.Location.Param, v.Location.Method)
			}
			if x.Name == "" { // name is optional in the schema and trivy omits it
				x.Name = truncate(firstLine(string(v.Description)), 120)
			}
			for _, id := range v.Identifiers {
				if id.Type == "cve" {
					x.CVE = truncate(id.Value, 120)
					break
				}
			}
			if x.Name == "" {
				x.Name = firstNonEmpty(x.CVE, x.Package)
			}
			buckets[k] = append(buckets[k], x)
		}
		if err := expectDelim(dec, ']'); err != nil {
			return nil, err
		}
	}
	out := make([]Vulnerability, 0, maxVulnerabilities)
	for _, b := range buckets {
		out = append(out, b...)
	}
	if len(out) > maxVulnerabilities {
		out = out[:maxVulnerabilities]
	}
	var scannedPtr *int
	if p.name == "dast" {
		scannedPtr = &scanned
	}
	// Round-trip through JSON so the API returns it as-is, like the other parsers.
	b, err := json.Marshal(struct {
		Total            int             `json:"total"`
		Counts           map[string]int  `json:"counts"`
		Scanner          string          `json:"scanner,omitempty"`
		ScannedResources *int            `json:"scanned_resources,omitempty"`
		Vulnerabilities  []Vulnerability `json:"vulnerabilities"`
	}{total, counts, scanner, scannedPtr, out})
	if err != nil {
		return nil, err
	}
	var res any
	err = json.Unmarshal(b, &res)
	return res, err
}

const maxText = 2000

// dastFinding keeps only what is safe to show; location is the raw host, path, param and HTTP method; evidence is never kept.
func dastFinding(x Vulnerability, host, path, param, method lenient) Vulnerability {
	out := Vulnerability{
		Severity: x.Severity, Name: truncate(x.Name, 200), Host: hostOnly(string(host)), HTTPMethod: truncate(strings.ToUpper(string(method)), 16),
		Path: truncate(stripQuery(string(path)), 300), Param: truncate(string(param), 120),
		Description: truncate(x.Description, maxText), Solution: truncate(x.Solution, maxText), Links: clipLinks(x.Links), Identifiers: clipIdentifiers(x.Identifiers),
	}
	return out
}

func clipIdentifiers(ids []Identifier) []Identifier {
	var out []Identifier
	for _, id := range ids {
		out = append(out, Identifier{Type: truncate(id.Type, 40), Name: truncate(id.Name, 120), Value: truncate(id.Value, 120), URL: truncate(id.URL, 500)})
	}
	return out
}

func clipLinks(links []Link) []Link {
	var out []Link
	for _, l := range links {
		out = append(out, Link{Name: truncate(l.Name, 120), URL: truncate(l.URL, 500)})
	}
	return out
}

func stripQuery(s string) string {
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		return s[:i]
	}
	return s
}

// hostOnly keeps an optional scheme and host[:port] and returns "" for anything else: userinfo, path, query
// and fragment can carry credentials or tokens, and the value is untrusted so it is not parsed as a URL.
func hostOnly(s string) string {
	scheme := ""
	if i := strings.Index(s, "://"); i > 0 && i <= 10 && strings.Trim(s[:i], "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ") == "" {
		scheme, s = s[:i+3], s[i+3:]
	} else {
		s = strings.TrimPrefix(s, "//")
	}
	if i := strings.LastIndex(s, "@"); i >= 0 {
		s = s[i+1:]
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	host, port := s, ""
	if strings.HasPrefix(s, "[") {
		i := strings.Index(s, "]")
		if i < 0 {
			return ""
		}
		host, port = s[:i+1], s[i+1:]
		if port != "" && !strings.HasPrefix(port, ":") {
			return ""
		}
		port = strings.TrimPrefix(port, ":")
	} else if i := strings.Index(s, ":"); i >= 0 {
		host, port = s[:i], s[i+1:]
	}
	if host == "" || len(s) > 200 || strings.Trim(host, "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ.-_:[]%") != "" || strings.Trim(port, "0123456789") != "" {
		return ""
	}
	if port != "" {
		host += ":" + port
	}
	return scheme + host
}

// readScan streams the scan object: the scanner name and how many resources were scanned, without keeping them.
func readScan(dec *json.Decoder) (name string, scanned int, err error) {
	t, err := dec.Token()
	if err != nil {
		return "", 0, err
	}
	if d, ok := t.(json.Delim); !ok || d != '{' {
		return "", 0, skipAfter(dec, t)
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return "", 0, err
		}
		switch key {
		case "scanner":
			var sc struct {
				Name lenient `json:"name"`
			}
			var typeErr *json.UnmarshalTypeError
			if err := dec.Decode(&sc); err != nil && !errors.As(err, &typeErr) {
				return "", 0, err
			}
			name = truncate(string(sc.Name), 80)
		case "scanned_resources":
			t, err := dec.Token()
			if err != nil {
				return "", 0, err
			}
			if d, ok := t.(json.Delim); !ok || d != '[' {
				if err := skipAfter(dec, t); err != nil {
					return "", 0, err
				}
				continue
			}
			scanned = 0
			for dec.More() {
				if err := skipValue(dec); err != nil {
					return "", 0, err
				}
				scanned++
			}
			if _, err := dec.Token(); err != nil {
				return "", 0, err
			}
		default:
			if err := skipValue(dec); err != nil {
				return "", 0, err
			}
		}
	}
	_, err = dec.Token()
	return name, scanned, err
}

// intOrZero and commitSha ignore values of the wrong type so one odd finding cannot fail the report.
func intOrZero(raw json.RawMessage) int {
	var n int
	if json.Unmarshal(raw, &n) != nil {
		return 0
	}
	return n
}

func commitSha(raw json.RawMessage) string {
	var c struct {
		Sha string `json:"sha"`
	}
	if json.Unmarshal(raw, &c) != nil {
		return ""
	}
	return c.Sha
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

func expectDelim(dec *json.Decoder, want json.Delim) error {
	t, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := t.(json.Delim); !ok || d != want {
		return fmt.Errorf("unexpected JSON structure, want %v", want)
	}
	return nil
}

// skipValue discards the next value without building it in memory.
func skipValue(dec *json.Decoder) error {
	t, err := dec.Token()
	if err != nil {
		return err
	}
	return skipAfter(dec, t)
}

// skipAfter discards the rest of a value whose first token t was already read.
func skipAfter(dec *json.Decoder, t json.Token) error {
	if d, ok := t.(json.Delim); !ok || d == ']' || d == '}' {
		return nil
	}
	for depth := 1; depth > 0; {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		if d, ok := t.(json.Delim); ok {
			if d == '{' || d == '[' {
				depth++
			} else {
				depth--
			}
		}
	}
	return nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
