// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions

import "github.com/synnaxlabs/x/set"

// versionOwnedGo are the @go expressions a version file records: the persistence
// declarations, the wire tags and hand-written JSON decoder of the struct a version
// declares, the imex marker that dates a resource's export history, and the entry
// marker that names a Gorp table.
var versionOwnedGo = set.New(
	"marshal", "wire", "json", "hand", "migrate", "imex", "entry",
)

// versionOwned reports whether a domain expression belongs to the version files: the
// live file must match chain resolution on it exactly. The resource type is version
// owned because stored ontology keys hold it, a removed enum member because stored data
// may hold it, and an enum that drops unknown values because its stored codec drops
// them. Everything else (outputs, language bindings, validation, indexing) is
// live-owned and authored directly in the live file.
func versionOwned(domain, exprName string) bool {
	switch domain {
	case "key", "doc", "resource", "removed", "unknown":
		return true
	case "go":
		return versionOwnedGo.Contains(exprName)
	default:
		return false
	}
}
