// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the frozen version 1 format of a stored Arc and the migrations that
// lift stored Arcs from version 0 to it.
package v1

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/x/encoding/msgpack"
)

// renameSetStatus rewrites every deprecated set_status flow node in a to status.set.
func renameSetStatus(_ context.Context, a Arc) (Arc, error) {
	for i, n := range a.Graph.Nodes {
		if n.Type != "set_status" {
			continue
		}
		n.Type = "status.set"
		// The TS client stores the key in snake case. Camel case is read as a fallback.
		key := legacyStatusConfigString(n.Config, "statusKey", "")
		n.Config = msgpack.EncodedJSON{
			"key_or_name": legacyStatusConfigString(n.Config, "status_key", key),
			"variant":     legacyStatusConfigString(n.Config, "variant", "success"),
			"message":     legacyStatusConfigString(n.Config, "message", ""),
		}
		a.Graph.Nodes[i] = n
	}
	return a, nil
}

// legacyStatusConfigString returns the string value stored at key in config, falling
// back to def when the key is absent or does not hold a string.
func legacyStatusConfigString(config msgpack.EncodedJSON, key, def string) string {
	if v, ok := config[key].(string); ok {
		return v
	}
	return def
}

// dropProgramStatusMigration lifts stored arcs from v0 to v1, dropping the persisted
// program status.
var dropProgramStatusMigration = migrate.NewEntry(
	"v54_drop_program_status", autoMigrateArc,
)

// renameSetStatusMigration renames legacy set_status graph nodes onto the current node
// type.
var renameSetStatusMigration = migrate.NewEntry(
	"v55_rename_set_status", renameSetStatus,
)

// Migrations is the ordered set of migrations introduced at this version.
var Migrations = []gorp.Migration{
	dropProgramStatusMigration, renameSetStatusMigration,
}
