// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package tree

import (
	"slices"
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// Policy is what a heal does with a link that holds the key of a deleted channel.
type Policy uint8

const (
	// PolicyKeep leaves the link on the deleted key.
	PolicyKeep Policy = iota + 1
	// PolicyRetarget moves the link onto the channel that takes the path.
	PolicyRetarget
)

// Policies maps each reference with a link to a channel to its Policy.
type Policies struct {
	// Links maps references to their Policy.
	Links map[gorp.ReferenceID]Policy
	// Kept reports whether every reference of a table keeps its links, such as the
	// tables of task configs, so that a heal never moves a hardware binding.
	Kept func(table string) bool
}

// Retargets reports whether a heal moves the links of the reference with id.
func (p Policies) Retargets(id gorp.ReferenceID) bool {
	policy, _ := p.of(id)
	return policy == PolicyRetarget
}

func (p Policies) of(id gorp.ReferenceID) (Policy, bool) {
	if p.Kept != nil && p.Kept(id.Table) {
		return PolicyKeep, true
	}
	policy, ok := p.Links[id]
	return policy, ok
}

// Check returns an error unless each reference of db to the channel table maps to
// exactly one Policy, each Policy in Links is valid and names one of those references,
// no entry names a table that Kept keeps whole, and each reference that retargets can.
// Call it once every table that holds links to channels has opened.
func (p Policies) Check(db *gorp.DB) error {
	refs := db.References(string(resource.TypeChannel))
	var invalid, kept, stale, unmapped, fixed []string
	held := make(set.Set[gorp.ReferenceID], len(refs))
	for _, r := range refs {
		held.Add(r.ID)
	}
	for id, policy := range p.Links {
		switch {
		case policy != PolicyKeep && policy != PolicyRetarget:
			invalid = append(invalid, referenceText(id))
		case p.Kept != nil && p.Kept(id.Table):
			kept = append(kept, referenceText(id))
		case !held.Contains(id):
			stale = append(stale, referenceText(id))
		}
	}
	for _, r := range refs {
		policy, ok := p.of(r.ID)
		if !ok {
			unmapped = append(unmapped, referenceText(r.ID))
		} else if policy == PolicyRetarget && !r.Retargets {
			fixed = append(fixed, referenceText(r.ID))
		}
	}
	for _, f := range []struct {
		texts []string
		what  string
	}{
		{invalid, "no valid policy for %s"},
		{kept, "policies for %s, whose tables keep every link"},
		{stale, "policies for %s, which no table holds"},
		{unmapped, "no policy for %s"},
		{fixed, "%s cannot retarget"},
	} {
		if len(f.texts) > 0 {
			slices.Sort(f.texts)
			return errors.Newf("[channel.tree] - "+f.what, strings.Join(f.texts, ", "))
		}
	}
	return nil
}

func referenceText(id gorp.ReferenceID) string { return id.Table + "." + id.Name }
