// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
)

// unitAdopter is the service of a record that shows typed units beside the numbers of
// channels.
type unitAdopter interface {
	// AdoptUnits gives each record that shows a channel of first the unit of that
	// channel in place of a typed unit that would change its number. It leaves the
	// holders that keep accepts, and nil keep accepts none.
	AdoptUnits(
		ctx context.Context,
		tx gorp.Tx,
		first map[channel.Key]string,
		keep func(holder gorp.Target) bool,
	) error
}

// adoptUnits runs AdoptUnits of each of adopters for the channels of first, which maps
// each channel that has its first unit now to the text of the unit.
func adoptUnits(
	ctx context.Context,
	tx gorp.Tx,
	first map[channel.Key]string,
	keep func(holder gorp.Target) bool,
	adopters ...unitAdopter,
) error {
	if len(first) == 0 {
		return nil
	}
	for _, a := range adopters {
		if err := a.AdoptUnits(ctx, tx, first, keep); err != nil {
			return err
		}
	}
	return nil
}

// newUnitMigration returns the migration that keeps the numbers of adopters as they
// were for each channel that got its unit before a typed unit converted the number.
func newUnitMigration(
	channels *channel.Service,
	adopters ...unitAdopter,
) gorp.Migration {
	return migrate.New(
		"v63_adopt_channel_units",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			units, err := channels.AllUnitTexts(ctx, tx)
			if err != nil {
				return err
			}
			return adoptUnits(ctx, tx, units, nil, adopters...)
		},
	)
}
