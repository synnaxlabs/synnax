// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions holds the migration chain of stored Arc task configs.
package versions

import (
	"github.com/synnaxlabs/gorp"
	v4 "github.com/synnaxlabs/synnax/pkg/service/arc/task/versions/v4"
)

// Migrations is the ordered migration chain for stored Arc task configs.
var Migrations = []gorp.Migration{v4.Migration}
