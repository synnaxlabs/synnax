// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem/versions"
	"github.com/synnaxlabs/x/validate"
)

const (
	// TimeSpanZero represents the zero value for a TimeSpan.
	TimeSpanZero TimeSpan = versions.TimeSpanZero
	// TimeSpanMax represents the maximum possible TimeSpan.
	TimeSpanMax TimeSpan = versions.TimeSpanMax
	// Nanosecond is a 1 nanosecond TimeSpan.
	Nanosecond TimeSpan = versions.Nanosecond
	// Microsecond is a single microsecond TimeSpan.
	Microsecond TimeSpan = versions.Microsecond
	// Millisecond is a 1-millisecond TimeSpan.
	Millisecond TimeSpan = versions.Millisecond
	// Second is a 1-second TimeSpan.
	Second TimeSpan = versions.Second
	// Minute is a 1-minute TimeSpan.
	Minute TimeSpan = versions.Minute
	// Hour is a 1-hour TimeSpan.
	Hour TimeSpan = versions.Hour
	// Day is a 1-day long TimeSpan.
	Day TimeSpan = versions.Day
)

const (
	year       = 365 * Day
	month      = 30 * Day
	megasecond = 1_000_000 * Second
	// megasecondSymbol is matched in exact case, since in lowercase it is the
	// millisecond.
	megasecondSymbol = "Ms"
	// maxFractionDigits is the digit count past which a fraction changes a span by
	// less than a nanosecond.
	maxFractionDigits = 18
)

type spanUnit struct {
	name string
	span TimeSpan
}

// spanUnits holds lowercase names, matched in any case. The TypeScript TimeSpan.parse
// holds the same table.
var spanUnits = [...]spanUnit{
	{"y", year},
	{"yr", year},
	{"yrs", year},
	{"year", year},
	{"years", year},
	{"mo", month},
	{"mos", month},
	{"month", month},
	{"months", month},
	{"w", 7 * Day},
	{"wk", 7 * Day},
	{"wks", 7 * Day},
	{"week", 7 * Day},
	{"weeks", 7 * Day},
	{"d", Day},
	{"day", Day},
	{"days", Day},
	{"h", Hour},
	{"hr", Hour},
	{"hrs", Hour},
	{"hour", Hour},
	{"hours", Hour},
	{"m", Minute},
	{"min", Minute},
	{"mins", Minute},
	{"minute", Minute},
	{"minutes", Minute},
	{"s", Second},
	{"sec", Second},
	{"secs", Second},
	{"second", Second},
	{"seconds", Second},
	{"ms", Millisecond},
	{"msec", Millisecond},
	{"msecs", Millisecond},
	{"millisecond", Millisecond},
	{"milliseconds", Millisecond},
	// The Greek mu is the SI prefix; the micro sign is its compatibility form.
	{"μs", Microsecond},
	{"µs", Microsecond},
	{"us", Microsecond},
	{"usec", Microsecond},
	{"usecs", Microsecond},
	{"microsecond", Microsecond},
	{"microseconds", Microsecond},
	{"ns", Nanosecond},
	{"nsec", Nanosecond},
	{"nsecs", Nanosecond},
	{"nanosecond", Nanosecond},
	{"nanoseconds", Nanosecond},
	{"decade", 10 * year},
	{"decades", 10 * year},
	{"lustrum", 5 * year},
	{"lustra", 5 * year},
	{"lustrums", 5 * year},
	{"olympiad", 4 * year},
	{"olympiads", 4 * year},
	{"semester", 6 * month},
	{"semesters", 6 * month},
	{"fortnight", 14 * Day},
	{"fortnights", 14 * Day},
	{"decaday", 10 * Day},
	{"decadays", 10 * Day},
	{"deciday", 8640 * Second},
	{"decidays", 8640 * Second},
	{"centiday", 864 * Second},
	{"centidays", 864 * Second},
	{"moment", 90 * Second},
	{"moments", 90 * Second},
	{"milliday", 86400 * Millisecond},
	{"millidays", 86400 * Millisecond},
	{"microfortnight", 1209600 * Microsecond},
	{"microfortnights", 1209600 * Microsecond},
	{"megasecond", megasecond},
	{"megaseconds", megasecond},
	{"ks", 1000 * Second},
	{"kilosecond", 1000 * Second},
	{"kiloseconds", 1000 * Second},
	{"hs", 100 * Second},
	{"hectosecond", 100 * Second},
	{"hectoseconds", 100 * Second},
	{"das", 10 * Second},
	{"decasecond", 10 * Second},
	{"decaseconds", 10 * Second},
	{"ds", 100 * Millisecond},
	{"decisecond", 100 * Millisecond},
	{"deciseconds", 100 * Millisecond},
	{"cs", 10 * Millisecond},
	{"centisecond", 10 * Millisecond},
	{"centiseconds", 10 * Millisecond},
	{"shake", 10 * Nanosecond},
	{"shakes", 10 * Nanosecond},
}

// ParseTimeSpan parses a run of amounts and units, such as "30s", "2h 30min", "1.5
// hours", or ".5d", with the units of the TypeScript TimeSpan.parse. It also reads
// clock form: "1:30" is hours and minutes, "1:30:29.5" adds seconds. It returns an
// error that matches validate.ErrValidation when the text is neither form or
// overflows.
func ParseTimeSpan(text string) (TimeSpan, error) {
	trimmed := strings.TrimFunc(text, isSpace)
	if trimmed != "" {
		if span, ok := parseClock(trimmed); ok {
			return span, nil
		}
		if span, ok := parseUnitRun(trimmed); ok {
			return span, nil
		}
	}
	return 0, errors.Wrapf(
		validate.ErrValidation,
		`invalid time span %q: expected units such as "1h 30m" or a clock such as "1:30"`,
		trimmed,
	)
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// isSpace reports whether r is whitespace as the TypeScript \s reads it.
func isSpace(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\v', '\f', '\r', '\u00a0', '\u1680', '\u2028', '\u2029',
		'\u202f', '\u205f', '\u3000', '\ufeff':
		return true
	}
	return r >= '\u2000' && r <= '\u200a'
}

func skipSpaces(text string, pos int) int {
	for pos < len(text) {
		r, size := utf8.DecodeRuneInString(text[pos:])
		if !isSpace(r) {
			break
		}
		pos += size
	}
	return pos
}

func countDigits(text string, pos int) int {
	end := pos
	for end < len(text) && isDigit(text[end]) {
		end++
	}
	return end - pos
}

func mulSpan(a int64, b TimeSpan) (TimeSpan, bool) {
	if b != 0 && a > int64(TimeSpanMax/b) {
		return 0, false
	}
	return TimeSpan(a) * b, true
}

func addSpan(a, b TimeSpan) (TimeSpan, bool) {
	if a > TimeSpanMax-b {
		return 0, false
	}
	return a + b, true
}

func scaleSpan(whole, fraction string, span TimeSpan) (TimeSpan, bool) {
	var total TimeSpan
	if whole != "" {
		amount, err := strconv.ParseInt(whole, 10, 64)
		if err != nil {
			return 0, false
		}
		var ok bool
		if total, ok = mulSpan(amount, span); !ok {
			return 0, false
		}
	}
	if fraction == "" {
		return total, true
	}
	if len(fraction) > maxFractionDigits {
		fraction = fraction[:maxFractionDigits]
	}
	numerator, err := strconv.ParseInt(fraction, 10, 64)
	if err != nil {
		return 0, false
	}
	part := float64(numerator) * float64(span) / math.Pow10(len(fraction))
	return addSpan(total, TimeSpan(math.Round(part)))
}

func matchUnit(text string) (spanUnit, bool) {
	var (
		best  spanUnit
		found bool
	)
	for _, u := range spanUnits {
		if len(u.name) > len(text) || (found && len(u.name) <= len(best.name)) {
			continue
		}
		if strings.EqualFold(text[:len(u.name)], u.name) {
			best, found = u, true
		}
	}
	if found && len(best.name) == 2 && strings.HasPrefix(text, megasecondSymbol) {
		return spanUnit{name: megasecondSymbol, span: megasecond}, true
	}
	return best, found
}

func parseClockComponent(text string, pos *int, maxDigits int) (int64, bool) {
	n := countDigits(text, *pos)
	if n == 0 || n > maxDigits {
		return 0, false
	}
	v, err := strconv.ParseInt(text[*pos:*pos+n], 10, 64)
	*pos += n
	return v, err == nil
}

// parseClockSeconds parses the ":ss" or ":ss.fffffffff" that ends a clock.
func parseClockSeconds(text string, pos *int) (seconds, nanoseconds int64, ok bool) {
	if text[*pos] != ':' {
		return 0, 0, false
	}
	*pos++
	if seconds, ok = parseClockComponent(text, pos, 2); !ok || *pos == len(text) {
		return seconds, 0, ok
	}
	if text[*pos] != '.' {
		return 0, 0, false
	}
	*pos++
	start := *pos
	if nanoseconds, ok = parseClockComponent(text, pos, 9); !ok {
		return 0, 0, false
	}
	for range 9 - (*pos - start) {
		nanoseconds *= 10
	}
	return seconds, nanoseconds, true
}

// parseClock returns the span of text in clock form, or false when text is not a
// clock.
func parseClock(text string) (TimeSpan, bool) {
	pos := 0
	hours, ok := parseClockComponent(text, &pos, len(text))
	if !ok || pos >= len(text) || text[pos] != ':' {
		return 0, false
	}
	pos++
	minutes, ok := parseClockComponent(text, &pos, 2)
	if !ok {
		return 0, false
	}
	var seconds, nanoseconds int64
	if pos < len(text) {
		if seconds, nanoseconds, ok = parseClockSeconds(text, &pos); !ok {
			return 0, false
		}
	}
	if pos != len(text) {
		return 0, false
	}
	h, ok := mulSpan(hours, Hour)
	if !ok {
		return 0, false
	}
	rest := TimeSpan(minutes)*Minute + TimeSpan(seconds)*Second + TimeSpan(nanoseconds)
	return addSpan(h, rest)
}

func parseUnitRun(text string) (TimeSpan, bool) {
	var total TimeSpan
	pos := 0
	for pos < len(text) {
		wholeLen := countDigits(text, pos)
		whole := text[pos : pos+wholeLen]
		pos += wholeLen
		var fraction string
		if pos+1 < len(text) && text[pos] == '.' && isDigit(text[pos+1]) {
			fractionLen := countDigits(text, pos+1)
			fraction = text[pos+1 : pos+1+fractionLen]
			pos += 1 + fractionLen
		}
		if whole == "" && fraction == "" {
			return 0, false
		}
		pos = skipSpaces(text, pos)
		unit, ok := matchUnit(text[pos:])
		if !ok {
			return 0, false
		}
		pos += len(unit.name)
		pos = skipSpaces(text, pos)
		span, ok := scaleSpan(whole, fraction, unit.span)
		if !ok {
			return 0, false
		}
		if total, ok = addSpan(total, span); !ok {
			return 0, false
		}
	}
	return total, true
}
