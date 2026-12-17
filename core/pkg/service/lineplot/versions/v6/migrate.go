// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v6 holds the frozen version 6 format of a line plot. Migrations read it to
// upgrade stored and imported line plots.
package v6

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	v5 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v5"
)

func MigrateLinePlot(ctx context.Context, old v5.LinePlot) (LinePlot, error) {
	return autoMigrateLinePlot(ctx, old)
}

func MigrateRanges(ctx context.Context, old v5.Ranges) (Ranges, error) {
	return autoMigrateRanges(ctx, old)
}

var Migration = migrate.NewEntry("v58_custom_range", MigrateLinePlot)
