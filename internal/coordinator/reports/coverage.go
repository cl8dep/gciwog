package reports

import (
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
)

const maxCoverageFiles = 500

type CoverageFile struct {
	Path    string `json:"path"`
	Covered int    `json:"covered"`
	Valid   int    `json:"valid"`
}

// Coverage totals count every file; Files keeps only the maxCoverageFiles least covered ones.
type Coverage struct {
	LinesCovered    int            `json:"lines_covered"`
	LinesValid      int            `json:"lines_valid"`
	BranchesCovered int            `json:"branches_covered,omitempty"`
	BranchesValid   int            `json:"branches_valid,omitempty"`
	FilesTotal      int            `json:"files_total"`
	Files           []CoverageFile `json:"files"`
}

// coverageParser reads Cobertura (<coverage>) or JaCoCo (<report>) XML.
type coverageParser struct{ name string }

func (p coverageParser) Name() string { return p.name }

func attr(se xml.StartElement, name string) string {
	for _, a := range se.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func num(se xml.StartElement, name string) int {
	n, _ := strconv.Atoi(attr(se, name))
	return n
}

func (p coverageParser) Parse(r io.Reader) (any, error) {
	r, err := decompress(r)
	if err != nil {
		return nil, err
	}
	dec := xml.NewDecoder(r)
	root, want := "coverage", "cobertura"
	if p.name == "jacoco" {
		root, want = "report", "jacoco"
	}
	cov := &Coverage{Files: []CoverageFile{}}
	files := map[string]*CoverageFile{}
	hits := map[string]map[int]bool{} // Cobertura: classes of one file (inner classes) share its lines
	var stack []string
	seen := false
	var pkg, source string // JaCoCo: current package and sourcefile; Cobertura: current class file
	file := func(name string) *CoverageFile {
		f := files[name]
		if f == nil {
			f = &CoverageFile{Path: name}
			files[name] = f
		}
		return f
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			parent := ""
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			if len(stack) == 0 && t.Name.Local != root {
				return nil, fmt.Errorf("not a %s report: root element is %q", want, t.Name.Local)
			}
			seen = true
			stack = append(stack, t.Name.Local)
			switch {
			case p.name == "cobertura" && len(stack) == 1:
				cov.BranchesCovered, cov.BranchesValid = num(t, "branches-covered"), num(t, "branches-valid")
			case p.name == "cobertura" && t.Name.Local == "class":
				source = attr(t, "filename")
			case p.name == "cobertura" && t.Name.Local == "line" && parent == "lines" && len(stack) >= 3 && stack[len(stack)-3] == "class":
				if source == "" {
					break
				}
				if hits[source] == nil {
					hits[source] = map[int]bool{}
				}
				n := num(t, "number")
				hits[source][n] = hits[source][n] || num(t, "hits") > 0
			case p.name == "jacoco" && t.Name.Local == "package":
				pkg = attr(t, "name")
			case p.name == "jacoco" && t.Name.Local == "sourcefile":
				source = path.Join(pkg, attr(t, "name"))
			case p.name == "jacoco" && t.Name.Local == "counter" && parent == "sourcefile" && attr(t, "type") == "LINE":
				f := file(source)
				f.Covered += num(t, "covered")
				f.Valid += num(t, "covered") + num(t, "missed")
			case p.name == "jacoco" && t.Name.Local == "counter" && parent == "report" && attr(t, "type") == "BRANCH":
				cov.BranchesCovered = num(t, "covered")
				cov.BranchesValid = num(t, "covered") + num(t, "missed")
			}
		case xml.EndElement:
			stack = stack[:len(stack)-1]
			if p.name == "jacoco" && t.Name.Local == "package" {
				pkg = ""
			}
		}
	}
	if !seen {
		return nil, fmt.Errorf("empty %s report", want)
	}
	for name, lines := range hits {
		f := file(name)
		f.Valid = len(lines)
		for _, covered := range lines {
			if covered {
				f.Covered++
			}
		}
	}
	for _, f := range files {
		if f.Valid == 0 {
			continue
		}
		cov.LinesCovered += f.Covered
		cov.LinesValid += f.Valid
		cov.FilesTotal++
		cov.Files = append(cov.Files, *f)
	}
	sort.Slice(cov.Files, func(i, j int) bool {
		a, b := cov.Files[i], cov.Files[j]
		if l, r := a.Covered*b.Valid, b.Covered*a.Valid; l != r {
			return l < r
		}
		return a.Path < b.Path
	})
	if len(cov.Files) > maxCoverageFiles {
		cov.Files = cov.Files[:maxCoverageFiles]
	}
	return cov, nil
}
