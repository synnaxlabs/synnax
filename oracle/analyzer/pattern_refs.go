// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package analyzer

import (
	"strings"

	"github.com/synnaxlabs/oracle/domain/validation"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/set"
)

// patternRefs expands each `{Name}` in the file's pattern rules into the pattern of the
// type Name in the same file, so every later pass and generator sees the full regex.
type patternRefs struct {
	c        *analysisCtx
	done     set.Set[string]
	visiting set.Set[string]
}

func expandPatternRefs(c *analysisCtx) {
	p := patternRefs{c: c, done: make(set.Set[string]), visiting: make(set.Set[string])}
	for _, typ := range c.ownTypes() {
		p.expandType(typ.QualifiedName)
		if form, ok := typ.Form.(resolution.StructForm); ok {
			for _, f := range form.Fields {
				p.expandDomains(typ.QualifiedName+"."+f.Name, f.Domains)
			}
		}
		for _, a := range typ.Actions() {
			for _, f := range a.Fields {
				p.expandDomains(typ.QualifiedName+"."+a.Name+"."+f.Name, f.Domains)
			}
		}
	}
}

func (p patternRefs) expandType(qname string) {
	if p.done.Contains(qname) {
		return
	}
	if p.visiting.Contains(qname) {
		p.c.report(
			diagnostics.Errorf(nil, "%s has a pattern that references itself", qname),
		)
		p.done.Add(qname)
		return
	}
	typ, ok := p.c.table.Get(qname)
	if !ok || !p.c.owns(typ) {
		return
	}
	p.visiting.Add(qname)
	p.expandDomains(qname, typ.Domains)
	p.visiting.Remove(qname)
	p.done.Add(qname)
}

func (p patternRefs) expandDomains(name string, domains map[string]resolution.Domain) {
	for dName, d := range domains {
		exprs := make(resolution.Expressions, len(d.Expressions))
		changed := false
		for i, expr := range d.Expressions {
			exprs[i] = expr
			at := patternIndex(dName, expr)
			if at < 0 || !strings.Contains(expr.Values[at].StringValue, "{") {
				continue
			}
			values := append([]resolution.ExpressionValue(nil), expr.Values...)
			values[at].StringValue = p.expand(name, values[at].StringValue)
			exprs[i].Values = values
			changed = true
		}
		if changed {
			d.Expressions = exprs
			domains[dName] = d
		}
	}
}

// patternIndex returns the index of the regex value in expr when expr is a pattern rule
// of domain, or -1.
func patternIndex(domain string, expr resolution.Expression) int {
	if domain == "validate" && expr.Name == "pattern" && len(expr.Values) > 0 {
		return 0
	}
	if domain != "validate" && expr.Name == "validate" && len(expr.Values) > 1 &&
		expr.Values[0].IdentValue == "pattern" {
		return 1
	}
	return -1
}

func (p patternRefs) expand(name, pattern string) string {
	var b strings.Builder
	for _, atom := range regexAtoms(pattern) {
		if len(atom) > 2 && atom[0] == '{' && isIdentStart(atom[1]) {
			b.WriteString(p.resolve(name, atom[1:len(atom)-1]))
			continue
		}
		b.WriteString(atom)
	}
	return b.String()
}

// regexAtoms splits pattern into escapes (`\p`, `\P`, and `\x` take a `{...}`
// argument), character classes, `{Name}` references, and single bytes. A repeat such as
// `{2,4}` is single bytes.
func regexAtoms(pattern string) []string {
	var atoms []string
	for i := 0; i < len(pattern); {
		n := atomLen(pattern[i:])
		atoms = append(atoms, pattern[i:i+n])
		i += n
	}
	return atoms
}

func atomLen(s string) int {
	switch s[0] {
	case '\\':
		if len(s) > 2 && strings.IndexByte("pPx", s[1]) >= 0 && s[2] == '{' {
			return closingIndex(s, 3, '}')
		}
		return min(2, len(s))
	case '[':
		return classLen(s)
	case '{':
		for i := 1; i < len(s); i++ {
			if s[i] == '}' && i > 1 {
				return i + 1
			}
			if !isIdentStart(s[i]) && (i == 1 || s[i] < '0' || s[i] > '9') {
				return 1
			}
		}
	}
	return 1
}

// classLen returns the length of the character class that s starts with.
func classLen(s string) int {
	i := 1
	if i < len(s) && s[i] == '^' {
		i++
	}
	if i < len(s) && s[i] == ']' {
		i++
	}
	for i < len(s) {
		switch {
		case s[i] == '\\':
			i += 2
		case s[i] == '[' && i+1 < len(s) && strings.ContainsRune(":.=", rune(s[i+1])):
			i = closingIndex(s, i+2, ']')
		case s[i] == ']':
			return i + 1
		default:
			i++
		}
	}
	return len(s)
}

// closingIndex returns the index after the first c in s at or after from, or len(s).
func closingIndex(s string, from int, c byte) int {
	if j := strings.IndexByte(s[min(from, len(s)):], c); j >= 0 {
		return from + j + 1
	}
	return len(s)
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

// resolve returns the pattern of the type ref names, without its outer anchors, as a
// non-capturing group.
func (p patternRefs) resolve(name, ref string) string {
	typ, ok := p.c.table.Lookup(p.c.namespace, ref)
	if !ok || !p.c.owns(typ) {
		p.c.report(diagnostics.Errorf(
			nil,
			"%s has a pattern that references %s, which this file does not declare",
			name,
			ref,
		))
		return ""
	}
	chain := validation.TypeChain(
		resolution.TypeRef{Name: typ.QualifiedName},
		p.c.table,
	)
	for _, t := range chain {
		p.expandType(t.QualifiedName)
	}
	pattern := validation.TypeRules(chain).Pattern
	if pattern == nil {
		p.c.report(diagnostics.Errorf(
			nil, "%s has a pattern that references %s, which has no pattern", name, ref,
		))
		return ""
	}
	body, ok := anchoredBody(*pattern)
	if !ok {
		p.c.report(diagnostics.Errorf(
			nil,
			"%s has a pattern that references %s, whose pattern is not one ^...$ match",
			name,
			ref,
		))
		return ""
	}
	return "(?:" + body + ")"
}

// anchoredBody returns pattern without its outer ^ and $. It returns false unless
// pattern starts with ^, ends with $, and has no other anchor and no top-level |, so
// the body matches what pattern matches.
func anchoredBody(pattern string) (string, bool) {
	atoms := regexAtoms(pattern)
	if len(atoms) < 2 || atoms[0] != "^" || atoms[len(atoms)-1] != "$" {
		return "", false
	}
	body := atoms[1 : len(atoms)-1]
	depth := 0
	for _, a := range body {
		switch a {
		case "(":
			depth++
		case ")":
			depth--
		case "^", "$":
			return "", false
		case "|":
			if depth == 0 {
				return "", false
			}
		}
	}
	return strings.Join(body, ""), true
}
