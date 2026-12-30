// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the version 1 format of an enumeration, the latest one. The
// enumeration package aliases its types, and migrations upgrade older stored
// enumerations to it.
package v1

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	v0 "github.com/synnaxlabs/synnax/pkg/service/enumeration/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// MigrateEnumeration lifts an enumeration from v0 to v1. It has no project.
func MigrateEnumeration(ctx context.Context, old v0.Enumeration) (Enumeration, error) {
	return autoMigrateEnumeration(ctx, old)
}

// Migration lifts stored enumerations from v0 to v1. Each one stays Core-wide.
var Migration = migrate.NewEntry("v63_enumeration_project", MigrateEnumeration)

// NameMigration corrects the name of each stored enumeration that breaks the rule of
// resource.Name.
var NameMigration = resource.NewNameMigration[Key](
	"Enumeration",
	func(e *Enumeration) string { return e.Name },
	func(e *Enumeration, name string) { e.Name = name },
)
