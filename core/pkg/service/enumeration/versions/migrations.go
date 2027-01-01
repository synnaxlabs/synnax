// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions holds the stored formats of an enumeration and the ordered
// migrations that upgrade stored enumerations to the latest format.
package versions

import (
	"github.com/synnaxlabs/gorp"
	v1 "github.com/synnaxlabs/synnax/pkg/service/enumeration/versions/v1"
)

// Migrations is the ordered migration chain for stored enumerations.
var Migrations = []gorp.Migration{v1.Migration, v1.NameMigration}
