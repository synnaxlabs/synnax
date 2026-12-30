// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0

// arcDirectoryType is the resource type that releases up to v0.62 gave an Arc folder.
const arcDirectoryType Type = "arc_directory"

// RenameArcDirectory returns id with the type TypeArcFolder when id has the type that
// releases up to v0.62 gave an Arc folder, and whether it did.
func RenameArcDirectory(id ID) (ID, bool) {
	if id.Type != arcDirectoryType {
		return id, false
	}
	id.Type = TypeArcFolder
	return id, true
}
