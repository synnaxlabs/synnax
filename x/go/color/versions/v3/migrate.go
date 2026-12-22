// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v3

import (
	"context"

	v2 "github.com/synnaxlabs/x/color/versions/v2"
)

// MigrateBand converts a v2 band to v3. The band is not normal, so a band that warned
// still does.
func MigrateBand(ctx context.Context, old v2.Band) (Band, error) {
	return autoMigrateBand(ctx, old)
}

// MigrateScale converts a v2 scale to v3.
func MigrateScale(ctx context.Context, old v2.Scale) (Scale, error) {
	return autoMigrateScale(ctx, old)
}
