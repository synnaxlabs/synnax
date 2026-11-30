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
	for i := 0; i < len(pattern); i++ {
		if pattern[i] == '\\' && i+1 < len(pattern) {
			b.WriteString(pattern[i : i+2])
			i++
			continue
		}
		if ref, n := patternRef(pattern[i:]); n > 0 {
			b.WriteString(p.resolve(name, ref))
			i += n - 1
			continue
		}
		b.WriteByte(pattern[i])
	}
	return b.String()
}

// patternRef returns the type name and length of the `{Name}` reference that s starts
// with, or a length of 0. A repeat such as `{2,4}` is not a reference.
func patternRef(s string) (string, int) {
	if len(s) < 3 || s[0] != '{' || !isIdentStart(s[1]) {
		return "", 0
	}
	for i := 2; i < len(s); i++ {
		if s[i] == '}' {
			return s[1:i], i + 1
		}
		if !isIdentStart(s[i]) && (s[i] < '0' || s[i] > '9') {
			return "", 0
		}
	}
	return "", 0
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

// resolve returns the pattern of the type ref names, without its outer anchors, as a
// non-capturing group.
func (p patternRefs) resolve(name, ref string) string {
	typ, ok := p.c.table.Lookup(p.c.namespace, ref)
	if !ok || typ.Namespace != p.c.namespace {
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
	return "(?:" + unanchored(*pattern) + ")"
}

// unanchored returns pattern without a leading ^ and an unescaped trailing $.
func unanchored(pattern string) string {
	pattern = strings.TrimPrefix(pattern, "^")
	if !strings.HasSuffix(pattern, "$") {
		return pattern
	}
	body := pattern[:len(pattern)-1]
	escapes := len(body) - len(strings.TrimRight(body, `\`))
	if escapes%2 == 1 {
		return pattern
	}
	return body
}
