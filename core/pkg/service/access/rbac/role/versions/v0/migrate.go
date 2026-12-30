// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the version 0 format of a role, which is the current format. Its
// migrations re-key stored roles, re-encode them from MessagePack to Orc, name roles
// that have no name, and trim names.
package v0

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// Migration re-encodes stored roles from MessagePack to Orc.
var Migration = migrate.Codec[Key, Role]("msgpack_to_orc")

// NormalizeKeys re-keys Role rows stored under the pre-v0.54 key format.
var NormalizeKeys = migrate.NormalizeKeys[Key, Role]("Role")

// NameMigration names each stored role that has an empty name "Role <key>",
// where <key> is the first eight characters of its key.
var NameMigration = migrate.NewEntry(
	"v60_require_name",
	func(_ context.Context, r Role) (Role, error) {
		if r.Name == "" {
			r.Name = "Role " + r.Key.String()[:8]
		}
		return r, nil
	},
)

// TrimNameMigration corrects the name of each stored role that breaks the rule of
// resource.Name.
var TrimNameMigration = resource.NewNameMigration[Key](
	"Role",
	func(r *Role) string { return r.Name },
	func(r *Role, name string) { r.Name = name },
)
