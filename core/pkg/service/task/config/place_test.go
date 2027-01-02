// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package config_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	arcversions "github.com/synnaxlabs/synnax/pkg/service/arc/task/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Placement", func() {
	var (
		a = task.ResourceID(uuid.New())
		b = task.ResourceID(uuid.New())
	)
	open := func(
		ctx SpecContext,
		placement *config.Placement[*arctask.Config],
	) (config.Store, uuid.UUID) {
		GinkgoHelper()
		store := MustOpen(config.OpenService(
			ctx,
			config.ServiceConfig[arctask.Config, *arctask.Config]{
				DB:            db,
				Type:          testType,
				Ladder:        arcversions.ConfigLadder,
				SetEntryKey:   (*arctask.Config).SetKey,
				PatchEntry:    (*arctask.Config).Patch,
				HashEntry:     (*arctask.Config).HashContent,
				ValidateEntry: (*arctask.Config).Validate,
				Placement:     placement,
			},
		))
		tasks := MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     db,
			Stores: []config.Store{store},
		}))
		return store, MustSucceed(tasks.Create(ctx, store, msgpack.EncodedJSON{
			"arc_key": uuid.New(),
		}))
	}
	place := func(
		_ context.Context,
		_ gorp.Snapshot,
		c *arctask.Config,
		at config.Point,
	) (config.Fit, error) {
		return config.Fit{Edits: []patch.Set{
			{Path: []string{at.Entry}, Value: c.Key.String()},
		}}, nil
	}
	one := &config.Placement[*arctask.Config]{Place: place}
	several := &config.Placement[*arctask.Config]{
		Place: place,
		Beside: func(
			_ context.Context,
			_ gorp.Snapshot,
			from, to resource.ID,
		) (bool, error) {
			return from == a && to == b, nil
		},
	}

	Describe("Places", func() {
		DescribeTable("Should return whether the entries of the type can move",
			func(
				ctx SpecContext,
				placement *config.Placement[*arctask.Config],
				expected bool,
			) {
				store, _ := open(ctx, placement)
				Expect(store.Places()).To(Equal(expected))
			},
			Entry("a type that moves them", one, true),
			Entry("a type that does not", nil, false),
		)
	})

	DescribeTable("OneDevice should return whether each task has one device",
		func(
			ctx SpecContext,
			placement *config.Placement[*arctask.Config],
			expected bool,
		) {
			store, _ := open(ctx, placement)
			Expect(store.OneDevice()).To(Equal(expected))
		},
		Entry("a type that puts all entries on one", one, true),
		Entry("a type whose entries can be on several", several, false),
		Entry("a type whose entries cannot move", nil, false),
	)

	DescribeTable("Sharing should return who can use a port with an entry",
		func(
			ctx SpecContext,
			placement *config.Placement[*arctask.Config],
			expected config.Sharing,
		) {
			store, _ := open(ctx, placement)
			Expect(store.Sharing()).To(Equal(expected))
		},
		Entry("a type that names none", one, config.Shared),
		Entry(
			"a type that names it",
			&config.Placement[*arctask.Config]{
				Place: place, Sharing: config.NotShared,
			},
			config.NotShared,
		),
		Entry("a type whose entries cannot move", nil, config.Shared),
	)

	DescribeTable("SameTerminal should return the other names of a terminal",
		func(
			ctx SpecContext,
			placement *config.Placement[*arctask.Config],
			expected ...string,
		) {
			store, _ := open(ctx, placement)
			Expect(store.SameTerminal(ctx, db, config.Point{Address: "AIN4"})).
				To(HaveExactElements(expected))
		},
		Entry("a type that names none", one),
		Entry(
			"a type that names them",
			&config.Placement[*arctask.Config]{Place: place, SameTerminal: func(
				_ context.Context,
				_ gorp.Snapshot,
				at config.Point,
			) ([]string, error) {
				return []string{"DIO for " + at.Address}, nil
			}},
			"DIO for AIN4",
		),
		Entry("a type whose entries cannot move", nil),
	)

	It("EntryNotFound should name the entry", func() {
		Expect(config.EntryNotFound("ox")).To(SatisfyAll(
			MatchError(query.ErrNotFound), MatchError(ContainSubstring("ox")),
		))
	})

	Describe("Place", func() {
		It("Should return the edits for the stored config", func(ctx SpecContext) {
			store, key := open(ctx, one)
			Expect(store.Place(ctx, db, key, config.Point{Entry: "x"})).
				To(HaveField("Edits", Equal([]patch.Set{
					{Path: []string{"x"}, Value: key.String()},
				})))
		})

		It("Should return an error when no config has the key", func(ctx SpecContext) {
			store, _ := open(ctx, one)
			Expect(store.Place(ctx, db, uuid.New(), config.Point{})).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should refuse a type whose entries cannot move", func(ctx SpecContext) {
			store, key := open(ctx, nil)
			Expect(store.Place(ctx, db, key, config.Point{})).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("have no address to change")),
				))
		})
	})

	Describe("Beside", func() {
		DescribeTable(
			"Should return whether one task can use both devices",
			func(
				ctx SpecContext,
				placement *config.Placement[*arctask.Config],
				from, to resource.ID,
				expected bool,
			) {
				store, _ := open(ctx, placement)
				Expect(store.Beside(ctx, db, from, to)).To(Equal(expected))
			},
			Entry("one device twice", one, a, a, true),
			Entry(
				"two devices of a type that has one device in a task",
				one,
				a,
				b,
				false,
			),
			Entry("two devices that the type allows together", several, a, b, true),
			Entry("two devices that the type keeps apart", several, b, a, false),
			Entry("two devices of a type whose entries cannot move", nil, a, b, false),
		)
	})
})

var _ = Describe("NoAddress", func() {
	It("Should return a validation error that ErrNoAddress matches", func() {
		Expect(config.NoAddress("a %s reads no thermocouples", "T4")).To(SatisfyAll(
			MatchError(config.ErrNoAddress),
			MatchError(validate.ErrValidation),
			MatchError("a T4 reads no thermocouples"),
		))
	})
})

var _ = Describe("NewTextPlacement", func() {
	type point struct{ entry, address string }
	place := func(
		ctx SpecContext,
		at config.Point,
	) (config.Fit, error) {
		return config.NewTextPlacement(
			"tag",
			func(points []point) []point { return points },
			func(p point) (string, string) { return p.entry, p.address },
			config.NotShared,
		).Place(ctx, db, []point{{"a", "Level"}, {"b", "Speed"}}, at)
	}

	It("Should return the edit of the text field", func(ctx SpecContext) {
		Expect(place(ctx, config.Point{Entry: "b", Address: "Torque"})).
			To(HaveField("Edits", Equal([]patch.Set{
				{Path: []string{"tag"}, Value: "Torque"},
			})))
	})

	It("Should return no edits for an entry that is already there", func(
		ctx SpecContext,
	) {
		Expect(place(ctx, config.Point{Entry: "b", Address: "Speed"})).To(BeZero())
	})

	It("Should refuse an empty address", func(ctx SpecContext) {
		Expect(place(ctx, config.Point{Entry: "b"})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("needs an address")),
		))
	})

	It("Should return an error for an entry that the config lacks", func(
		ctx SpecContext,
	) {
		Expect(place(ctx, config.Point{Entry: "c", Address: "Speed"})).Error().
			To(MatchError(query.ErrNotFound))
	})
})
