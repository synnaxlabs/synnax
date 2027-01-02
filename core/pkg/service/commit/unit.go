// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package commit

import (
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// global is the key of the commit of the Global tier.
var global = uuid.MustParse("3bb8c321-c753-4109-971a-f6dc58e70fac")

// keyOf returns the key of the commit of a unit, so each unit has at most one.
func keyOf(p *project.Key) Key {
	if p == nil {
		return global
	}
	return *p
}

// UnitResourceID returns the resource ID of the commit of a unit: the project p, or the
// Global tier when p is nil. The unit may have no commit yet.
func UnitResourceID(p *project.Key) resource.ID { return resourceID(keyOf(p)) }

// MatchUnit returns a filter for the commit of a unit: the project p, or the Global
// tier when p is nil. A unit that has applied nothing has none.
func MatchUnit(p *project.Key) Filter { return MatchKeys(keyOf(p)) }
