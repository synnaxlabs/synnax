// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package casing provides shared snake/camel conversion helpers used across Oracle
// plugins. Field-name conversions go through FieldSnake, which preserves the
// author's spelling when the field is already a valid snake_case identifier so
// domain names like axis keys (x1, y1) are not split on letter-digit boundaries.
package casing

import (
	"strings"

	"github.com/samber/lo"
)

// spellings maps lower-case words to their spelling in PascalCase identifiers, so every
// language and every kind of identifier spells a word the same way. Initialisms are
// fully upper-cased; brand names and units keep their own spelling.
var spellings = map[string]string{
	"ac":       "AC",
	"acl":      "ACL",
	"ai":       "AI",
	"ao":       "AO",
	"api":      "API",
	"ascii":    "ASCII",
	"can":      "CAN",
	"ci":       "CI",
	"cjc":      "CJC",
	"co":       "CO",
	"cpu":      "CPU",
	"css":      "CSS",
	"csv":      "CSV",
	"dbc":      "DBC",
	"dc":       "DC",
	"di":       "DI",
	"dns":      "DNS",
	"do":       "DO",
	"eof":      "EOF",
	"ethercat": "EtherCAT",
	"guid":     "GUID",
	"html":     "HTML",
	"http":     "HTTP",
	"https":    "HTTPS",
	"hz":       "Hz",
	"icd":      "ICD",
	"id":       "ID",
	"iepe":     "IEPE",
	"iex":      "IEx",
	"io":       "IO",
	"ip":       "IP",
	"iso":      "ISO",
	"json":     "JSON",
	"lhs":      "LHS",
	"nan":      "NaN",
	"ni":       "NI",
	"oidc":     "OIDC",
	"opcua":    "OPCUA",
	"pdo":      "PDO",
	"qps":      "QPS",
	"ram":      "RAM",
	"rhs":      "RHS",
	"rms":      "RMS",
	"rpc":      "RPC",
	"rpm":      "RPM",
	"rtd":      "RTD",
	"rtsp":     "RTSP",
	"sla":      "SLA",
	"smtp":     "SMTP",
	"sql":      "SQL",
	"ssh":      "SSH",
	"svg":      "SVG",
	"tcp":      "TCP",
	"tls":      "TLS",
	"ttl":      "TTL",
	"udp":      "UDP",
	"ui":       "UI",
	"uid":      "UID",
	"uri":      "URI",
	"url":      "URL",
	"usb":      "USB",
	"utc":      "UTC",
	"utf":      "UTF",
	"uuid":     "UUID",
	"vex":      "VEx",
	"vm":       "VM",
	"xlsx":     "XLSX",
	"xml":      "XML",
	"xmpp":     "XMPP",
	"xss":      "XSS",
	"xtce":     "XTCE",
	"xy":       "XY",
}

// spelling returns the listed PascalCase spelling of one word, matched
// case-insensitively, with a trailing "s" kept for plurals ("ids" -> "IDs"). It
// returns false for an unlisted word.
func spelling(word string) (string, bool) {
	lower := strings.ToLower(word)
	if s, ok := spellings[lower]; ok {
		return s, true
	}
	if singular, ok := strings.CutSuffix(lower, "s"); ok {
		if s, ok := spellings[singular]; ok {
			return s + "s", true
		}
	}
	return "", false
}

// Spell returns the PascalCase spelling of one word: its listed spelling, or else the
// word capitalized. A word whose listed spelling is wrong in context, such as the verb
// "can", needs a per-identifier override in the generator.
func Spell(word string) string {
	if s, ok := spelling(word); ok {
		return s
	}
	return lo.Capitalize(word)
}

// Label converts an identifier to sentence-case words for messages a user reads:
// "resource_name" -> "Resource name", "redirect_uri" -> "Redirect URI". Listed words
// take their spelling, along with their plurals ("ids" -> "IDs").
func Label(s string) string {
	words := strings.Split(TypeSnake(s), "_")
	for i, w := range words {
		if spelled, ok := spelling(w); ok {
			words[i] = spelled
		} else if i == 0 {
			words[i] = lo.Capitalize(w)
		}
	}
	return strings.Join(words, " ")
}

// pascalAcronym converts a snake_case (or mixed-case) identifier to PascalCase,
// spelling each whole underscore-delimited segment with Spell. Whole-segment matching
// means a word that merely contains an acronym (e.g. "email", "accel") is title-cased
// normally.
func pascalAcronym(s string) string {
	segs := strings.Split(TypeSnake(s), "_")
	for i, seg := range segs {
		if seg != "" {
			segs[i] = Spell(seg)
		}
	}
	return strings.Join(segs, "")
}

// CamelAcronym converts an identifier to camelCase while keeping known acronyms
// upper-cased after the first word. Only the leading word or acronym is lower-cased:
// "AIVoltageRMSChannel" -> "aiVoltageRMSChannel", "BaseAOChannel" -> "baseAOChannel",
// "RTDType" -> "rtdType", "Channel" -> "channel". Use this for generated type and
// schema-const identifiers. It must not be used for wire field keys, which have to
// match the naive snake/camel conversion the JSON codec performs.
func CamelAcronym(s string) string {
	if s == "" {
		return s
	}
	// Normalize snake_case/kebab-case or camelCase input to acronym-aware
	// PascalCase. Already-PascalCase input is used as-is: routing it back through
	// pascalAcronym would collapse adjacent acronyms ("AIRTD" -> "Airtd") that a
	// snake round-trip cannot re-split.
	p := s
	if isLower(s[0]) || strings.ContainsAny(s, "_-") {
		p = pascalAcronym(s)
	}
	// Lower-case only the leading word or acronym; the remainder is preserved verbatim
	// so embedded acronyms survive (the AO in "BaseAOChannel", the RMS in
	// "AIVoltageRMSChannel"). When known acronyms tile the leading uppercase run, only
	// the first is lowered ("AIRTDChannel" -> "aiRTDChannel"); otherwise the whole run
	// is lowered ("CJCSource" -> "cjcSource", "DICOMFile" -> "dicomFile").
	run := leadingAcronym(p)
	if acr := leadingKnownAcronym(p); acr != "" && tilesKnownAcronyms(p, len(run)) {
		return strings.ToLower(acr) + p[len(acr):]
	}
	if run != "" {
		return strings.ToLower(run) + p[len(run):]
	}
	return strings.ToLower(p[:1]) + p[1:]
}

// tilesKnownAcronyms reports whether a sequence of known acronyms at the start of s
// covers at least its first n characters.
func tilesKnownAcronyms(s string, n int) bool {
	i := 0
	for i < n {
		acr := leadingKnownAcronym(s[i:])
		if acr == "" {
			return false
		}
		i += len(acr)
	}
	return i > 0
}

// leadingKnownAcronym returns the longest known acronym that prefixes s as a whole
// upper-cased word, or "" if s does not begin with one. The character after the acronym
// (if any) must not be lowercase, so "Aircraft" does not match "ai".
func leadingKnownAcronym(s string) string {
	best := ""
	for word, up := range spellings {
		if up != strings.ToUpper(word) || len(up) <= len(best) ||
			!strings.HasPrefix(s, up) {
			continue
		}
		if len(s) > len(up) && isLower(s[len(up)]) {
			continue
		}
		best = up
	}
	return best
}

// VariantTypeName derives a discriminated-union variant's type name from the union's
// type name and the variant's discriminator value. The PascalCased variant prefixes the
// union name (e.g. "linear" under "Scale" -> "LinearScale", "coil" under "ReadChannel"
// -> "CoilReadChannel"). When the variant's first word is the union's leading acronym
// (e.g. value "ai_voltage" under union "AIChannel"), the acronym is written once:
// "AIVoltageChannel" rather than "AIVoltageAIChannel". A variant that is the whole
// acronym keeps it twice ("json" under "JSONField" -> "JSONJSONField"), so its name
// never equals the union's.
func VariantTypeName(unionName, variantValue string) string {
	variant := pascalAcronym(variantValue)
	if acr := leadingAcronym(unionName); acr != "" &&
		firstSegment(variantValue) == strings.ToLower(acr) &&
		variant != acr {
		return variant + unionName[len(acr):]
	}
	return variant + unionName
}

// VariantConstName derives the discriminator constant's name for a variant:
// the variant's type name suffixed with "Type" (e.g. "AIVoltageChannelType",
// "LinearScaleType").
func VariantConstName(unionName, variantValue string) string {
	return VariantTypeName(unionName, variantValue) + "Type"
}

// firstSegment returns the first underscore-delimited word of an identifier's
// snake_case form, lower-cased.
func firstSegment(s string) string {
	seg, _, _ := strings.Cut(TypeSnake(s), "_")
	return strings.ToLower(seg)
}

// QualifiedVariantTypeName is VariantTypeName for a union name that may carry a
// language qualifier (Go "ni.AIChannel", C++ "::ni::AIChannel"). The acronym rules
// read the leading characters of the name, so they must see the bare name: applying
// them to a qualified one silently skips the collapse and yields a variant name that
// disagrees with the union's own declaration. sep is the qualifier separator.
func QualifiedVariantTypeName(unionName, variantValue, sep string) string {
	qualifier, bare, ok := strings.CutLast(unionName, sep)
	if !ok {
		return VariantTypeName(unionName, variantValue)
	}
	return qualifier + sep + VariantTypeName(bare, variantValue)
}

// leadingAcronym returns the run of leading uppercase letters of s that form an
// acronym, excluding the final uppercase letter when it begins the next PascalCase word
// ("AIChannel" -> "AI", "RTDConfig" -> "RTD", "Scale" -> "").
func leadingAcronym(s string) string {
	var n int
	for n < len(s) && isUpper(s[n]) {
		n++
	}
	if n < len(s) && n > 0 && isLower(s[n]) {
		n--
	}
	if n < 2 {
		return ""
	}
	return s[:n]
}

// FieldSnake converts a schema field name to its canonical snake_case wire form. When
// the input is already a valid snake_case identifier (starts with a lowercase letter,
// contains only lowercase letters, digits, and underscores) it is returned unchanged so
// domain names like x1 or y1 survive the conversion. Otherwise the input is delegated
// to TypeSnake so camelCase (clientX), PascalCase (PascalCaseField), and identifiers
// with embedded digit-letter boundaries (Int8Value) are split normally.
func FieldSnake(s string) string {
	if isValidSnake(s) {
		return s
	}
	return TypeSnake(s)
}

// TypeSnake converts a PascalCase or mixed-case identifier to snake_case, honoring
// acronym-followed-by-word boundaries that lo.SnakeCase misses. Inputs like
// "SetXChannel" or "URLValue" become "set_x_channel" / "url_value" rather than lo's
// collapsed "set_xchannel" / "urlvalue". Already-snake input is returned unchanged.
//
// Implementation note: lo.SnakeCase's underlying word splitter handles lower-then-upper
// boundaries (tX) and the [A-Z][A-Z][a-z] acronym-end boundary, but the second pattern
// only fires when the regex engine has already advanced past the cap-cap pair via an
// earlier split. Inserting a separator before any cap-cap-lower run nudges the splitter
// to see the boundary on the next pass.
func TypeSnake(s string) string {
	if isValidSnake(s) {
		return s
	}
	return lo.SnakeCase(insertAcronymBoundaries(s))
}

// TypePascal converts an identifier to PascalCase, honoring the same
// acronym-followed-by-word boundaries TypeSnake recovers. SetXChannel stays SetXChannel
// rather than collapsing into SetXchannel. Use this instead of lo.PascalCase whenever
// the input might already be PascalCase with adjacent capital letters.
func TypePascal(s string) string {
	return lo.PascalCase(TypeSnake(s))
}

// TypeCamel converts an identifier to camelCase, honoring the same boundaries as
// TypePascal. setXChannel rather than setXchannel.
func TypeCamel(s string) string {
	return lo.CamelCase(TypeSnake(s))
}

// insertAcronymBoundaries returns s with a space inserted before any uppercase letter
// that is preceded by another uppercase letter and followed by a lowercase letter, so
// lo.SnakeCase splits at the word the acronym is hugging.
func insertAcronymBoundaries(s string) string {
	if len(s) < 3 {
		return s
	}
	out := make([]byte, 0, len(s)+4)
	for i := range len(s) {
		if i > 0 && i+1 < len(s) &&
			isUpper(s[i-1]) && isUpper(s[i]) && isLower(s[i+1]) {
			out = append(out, ' ')
		}
		out = append(out, s[i])
	}
	return string(out)
}

// isValidSnake reports whether s is a non-empty identifier composed of a leading
// lowercase letter followed by any mix of lowercase letters, digits, and underscores.
func isValidSnake(s string) bool {
	if s == "" {
		return false
	}
	if !isLower(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !isLower(c) && !isDigit(c) && c != '_' {
			return false
		}
	}
	return true
}

func isLower(c byte) bool { return c >= 'a' && c <= 'z' }
func isUpper(c byte) bool { return c >= 'A' && c <= 'Z' }
func isDigit(c byte) bool { return c >= '0' && c <= '9' }
