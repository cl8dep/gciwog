package pipeline

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const maxStartIn = 7 * 24 * 3600

var (
	startInPart  = regexp.MustCompile(`(\d{1,9})\s*([a-z]+)`)
	startInForm  = regexp.MustCompile(`^\d{1,9}\s*[a-z]+(\s*(,|and)?\s*\d{1,9}\s*[a-z]+)*$`)
	durationUnit = map[string]int{
		"s": 1, "sec": 1, "secs": 1, "second": 1, "seconds": 1,
		"m": 60, "min": 60, "mins": 60, "minute": 60, "minutes": 60,
		"h": 3600, "hr": 3600, "hrs": 3600, "hour": 3600, "hours": 3600,
		"d": 86400, "day": 86400, "days": 86400,
		"w": 604800, "week": 604800, "weeks": 604800,
	}
)

// delay returns start_in in seconds: required with when: delayed, invalid otherwise.
func delay(when string, startIn *yaml.Node) (int, error) {
	if when != Delayed {
		if startIn != nil {
			return 0, fmt.Errorf("line %d: start_in can only be used with when: delayed", startIn.Line)
		}
		return 0, nil
	}
	if startIn == nil {
		return 0, fmt.Errorf("start_in is required with when: delayed")
	}
	sec, err := parseDuration(startIn.Value)
	if err != nil {
		return 0, fmt.Errorf("line %d: start_in: %w", startIn.Line, err)
	}
	return sec, nil
}

// parseDuration reads "30 seconds", "10 minutes", "1h 30m" and the like, from 1 second to 1 week.
func parseDuration(s string) (int, error) {
	in := strings.ToLower(strings.TrimSpace(s))
	if !startInForm.MatchString(in) {
		return 0, fmt.Errorf("%q is not a duration such as 30 seconds or 1 hour", s)
	}
	total := 0
	for _, m := range startInPart.FindAllStringSubmatch(in, -1) {
		unit, ok := durationUnit[m[2]]
		if !ok {
			return 0, fmt.Errorf("unknown unit %q in %q", m[2], s)
		}
		n, _ := strconv.Atoi(m[1])
		total += n * unit
	}
	if total < 1 || total > maxStartIn {
		return 0, fmt.Errorf("%q must be between 1 second and 1 week", s)
	}
	return total, nil
}
