// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
)

// unitAdopter is the service of a record that holds numbers which a new unit of a
// channel would change.
type unitAdopter interface {
	// AdoptUnits changes each record that uses a channel of labels so that its numbers
	// stay the same under the new unit. It leaves the holders that keep accepts, and
	// nil keep accepts none.
	AdoptUnits(
		ctx context.Context,
		tx gorp.Tx,
		labels map[channel.Key]channel.UnitChange,
		keep func(holder gorp.Target) bool,
	) error
	// KeepUnits gives each record that uses the channel with key, and that names no
	// unit for it, the one that move leaves, so its numbers mean what they did. It
	// leaves the holders that keep accepts, and nil keep accepts none.
	KeepUnits(
		ctx context.Context,
		tx gorp.Tx,
		key channel.Key,
		move channel.UnitChange,
		keep func(holder gorp.Target) bool,
	) error
}

// keepUnits runs KeepUnits of each of adopters.
func keepUnits(
	ctx context.Context,
	tx gorp.Tx,
	key channel.Key,
	move channel.UnitChange,
	keep func(holder gorp.Target) bool,
	adopters ...unitAdopter,
) error {
	for _, a := range adopters {
		if err := a.KeepUnits(ctx, tx, key, move, keep); err != nil {
			return err
		}
	}
	return nil
}

// adoptUnits runs AdoptUnits of each of adopters.
func adoptUnits(
	ctx context.Context,
	tx gorp.Tx,
	labels map[channel.Key]channel.UnitChange,
	keep func(holder gorp.Target) bool,
	adopters ...unitAdopter,
) error {
	if len(labels) == 0 {
		return nil
	}
	for _, a := range adopters {
		if err := a.AdoptUnits(ctx, tx, labels, keep); err != nil {
			return err
		}
	}
	return nil
}

// unitChanger is the service of records whose numbers a change of the unit of a channel
// would change.
type unitChanger interface {
	// ChangeUnits changes each record that uses a channel of changes so that its
	// numbers stay as they are. It leaves the holders that keep accepts, and nil keep
	// accepts none.
	ChangeUnits(
		ctx context.Context,
		tx gorp.Tx,
		changes map[channel.Key]channel.UnitChange,
		keep func(holder gorp.Target) bool,
	) error
}

// changeUnits runs ChangeUnits of each of changers.
func changeUnits(
	ctx context.Context,
	tx gorp.Tx,
	changes map[channel.Key]channel.UnitChange,
	keep func(holder gorp.Target) bool,
	changers ...unitChanger,
) error {
	for _, c := range changers {
		if err := c.ChangeUnits(ctx, tx, changes, keep); err != nil {
			return err
		}
	}
	return nil
}

// newArcListMigration returns the migration that stores the channels of each Arc.
// AdoptUnits finds an Arc by them, and a Driver can give a channel its first unit as
// soon as the Core opens. The migration runs after each one that changes a stored Arc.
func newArcListMigration(arcs *arc.Service) gorp.Migration {
	return migrate.New(
		"v63_list_arc_channels",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			return arcs.StoreLists(ctx, tx)
		},
	)
}
