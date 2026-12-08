// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions selects the current format of HTTP task configs. It holds the
// migrations that lift stored configs to that format, and decodes imported configs of
// any exported version.
package versions

import (
	"github.com/synnaxlabs/gorp"
	v3 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v4"
	v5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
)

// ReadMigrations is the ordered migration chain for stored HTTP read task configs.
var ReadMigrations = []gorp.Migration{
	v3.Migration,
	v4.Migration,
	v5.ReadMigration,
	v5.ReadRepairMigration,
}

// WriteMigrations is the ordered migration chain for stored HTTP write task configs.
var WriteMigrations = []gorp.Migration{v5.WriteMigration, v5.WriteRepairMigration}
