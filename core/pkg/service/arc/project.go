// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc

import (
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/patch"
)

// sees reports whether a program of the project reader sees an entry of the project
// owner. A nil project is the Core-wide part. Every program sees its entries, and a
// program in it sees no entry of a project.
func sees(reader, owner *project.Key) bool {
	return owner == nil || reader != nil && *reader == *owner
}

func sameProject(a, b *project.Key) bool { return lo.FromPtr(a) == lo.FromPtr(b) }

// newProjectAction returns the action, built with set or remove, that gives a record
// the project p, or makes it Core-wide when p is nil.
func newProjectAction[A any](
	p *project.Key,
	set func(patch.Set) A,
	remove func(patch.Remove) A,
) A {
	const field = "project"
	if p == nil {
		return remove(patch.Remove{Key: field})
	}
	return set(patch.Set{Path: []string{field}, Value: *p})
}
