// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types

import (
	"slices"

	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/set"
)

const patchDomain = "patch"

// patched holds the types whose optional fields a path action can clear. The Core
// sends a cleared field to other sessions as null.
type patched struct {
	// documents are the structs that declare path actions, and the structs that they
	// extend, which hold the @patch fields that a document inherits.
	documents set.Set[string]
	// reached are the structs and unions that a @patch field holds, the types that
	// they hold in turn, and the parents that they extend.
	reached set.Set[string]
}

// clears reports whether a path action can clear the optional field of parent.
func (p patched) clears(field resolution.Field, parent resolution.Type) bool {
	if p.reached.Contains(parent.QualifiedName) {
		return true
	}
	return p.documents.Contains(parent.QualifiedName) &&
		domain.HasDomainFromField(field, patchDomain)
}

// collectPatched finds the documents of table and every type that their @patch fields
// reach.
func collectPatched(table *resolution.Table) patched {
	p := patched{documents: make(set.Set[string]), reached: make(set.Set[string])}
	for _, t := range table.StructTypes() {
		if domain.HasDomainFromType(t, patchDomain) {
			p.reach(t, table)
			continue
		}
		if !document(t) {
			continue
		}
		p.addDocument(t, table)
		for _, f := range resolution.UnifiedFields(t, table) {
			if domain.HasDomainFromField(f, patchDomain) {
				p.reachRef(f.Type, table)
			}
		}
	}
	return p
}

// document reports whether t declares path actions: an action that aliases or extends
// patch.Set.
func document(t resolution.Type) bool {
	form, ok := t.Form.(resolution.StructForm)
	isSet := func(r resolution.TypeRef) bool { return r.Name == "patch.Set" }
	return ok && slices.ContainsFunc(form.Actions, func(a resolution.Action) bool {
		return isSet(a.Alias) || slices.ContainsFunc(a.Extends, isSet)
	})
}

func (p patched) addDocument(t resolution.Type, table *resolution.Table) {
	if p.documents.Contains(t.QualifiedName) {
		return
	}
	p.documents.Add(t.QualifiedName)
	// A document is a struct, and a struct extends only structs.
	form, _ := t.Form.(resolution.StructForm)
	for _, ref := range form.Extends {
		if parent, _, ok := resolution.Dealias(ref, table); ok {
			p.addDocument(parent, table)
		}
	}
}

func (p patched) reachRef(ref resolution.TypeRef, table *resolution.Table) {
	for _, arg := range ref.TypeArgs {
		p.reachRef(arg, table)
	}
	if t, _, ok := resolution.Dealias(ref, table); ok {
		p.reach(t, table)
	}
}

func (p patched) reach(t resolution.Type, table *resolution.Table) {
	if p.reached.Contains(t.QualifiedName) {
		return
	}
	switch form := t.Form.(type) {
	case resolution.StructForm:
		p.reached.Add(t.QualifiedName)
		p.reachAll(form.Extends, table)
		for _, f := range form.Fields {
			p.reachRef(f.Type, table)
		}
	case resolution.UnionForm:
		p.reached.Add(t.QualifiedName)
		p.reachAll(form.Extends, table)
		for _, v := range form.Variants {
			p.reachRef(v.Type, table)
		}
	}
}

func (p patched) reachAll(refs []resolution.TypeRef, table *resolution.Table) {
	for _, ref := range refs {
		p.reachRef(ref, table)
	}
}
