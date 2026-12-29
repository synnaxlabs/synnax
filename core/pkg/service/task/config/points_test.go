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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	arcversions "github.com/synnaxlabs/synnax/pkg/service/arc/task/versions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Points", func() {
	Describe("DeviceID", func() {
		It("Should return the ID of the device with the key", func() {
			key := uuid.New()
			Expect(config.DeviceID(&key, task.ResourceID)).
				To(Equal(task.ResourceID(key)))
		})

		It("Should return the zero ID when there is no key", func() {
			Expect(config.DeviceID(nil, task.ResourceID)).To(Equal(resource.ID{}))
		})
	})

	Describe("InputPoints", func() {
		at := config.Point{
			Address: "AIN4", Device: task.ResourceID(uuid.New()), Disabled: true,
		}
		of := func(ch channel.Key) config.Point {
			p := at
			p.Channel = ch
			return p
		}

		It("Should return the point for the channel of the input", func() {
			Expect(config.InputPoints(1, nil, at)).To(Equal([]config.Point{of(1)}))
		})

		It("Should return the point for the channel of the raw readings last", func() {
			Expect(config.InputPoints(1, &scale.RawReadings{Channel: 2}, at)).
				To(Equal([]config.Point{of(1), of(2)}))
		})
	})

	Describe("CommandPoints", func() {
		It(
			"Should return the point for the command channel, then for the state channel",
			func() {
				dev := task.ResourceID(uuid.New())
				Expect(config.CommandPoints(1, 2, config.Point{
					Address:  "DIO4",
					Device:   dev,
					Disabled: true,
				})).To(Equal([]config.Point{
					{Address: "DIO4", Device: dev, Channel: 1, Disabled: true},
					{Address: "DIO4", Device: dev, Channel: 2, Disabled: true},
				}))
			},
		)
	})

	Describe("A store", func() {
		open := func(
			ctx SpecContext,
			points func(*arctask.Config) []config.Point,
		) (config.Store, uuid.UUID, uuid.UUID) {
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
					Points:        points,
				},
			))
			tasks := MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
				DB:     db,
				Stores: []config.Store{store},
			}))
			arcKey := uuid.New()
			key := MustSucceed(tasks.Create(ctx, store, msgpack.EncodedJSON{
				"arc_key": arcKey,
			}))
			return store, key, arcKey
		}
		// points returns three points, with the first and the last on one channel, at
		// addresses that start with the Arc key of c.
		points := func(c *arctask.Config) []config.Point {
			at := c.ArcKey.String()
			return []config.Point{
				{Channel: 1, Address: at + "/a"},
				{Channel: 2, Address: at + "/b", Disabled: true},
				{Channel: 1, Address: at + "/c"},
			}
		}

		Describe("Service.Points", func() {
			It("Should return the points of the stored config", func(ctx SpecContext) {
				store, key, arcKey := open(ctx, points)
				Expect(store.Points(ctx, db, key)).
					To(Equal(points(&arctask.Config{ArcKey: arcKey})))
			})

			It("Should return an error when no config has the key", func(
				ctx SpecContext,
			) {
				store, _, _ := open(ctx, points)
				Expect(store.Points(ctx, db, uuid.New())).Error().
					To(MatchError(query.ErrNotFound))
			})

			It("Should return no points for a type that finds none", func(
				ctx SpecContext,
			) {
				store, key, _ := open(ctx, nil)
				Expect(store.Points(ctx, db, key)).To(BeEmpty())
			})
		})

		Describe("Registry.Points", func() {
			It(
				"Should group the points of a config record by channel, in the order of "+
					"the config",
				func(ctx SpecContext) {
					store, key, arcKey := open(ctx, points)
					reg := MustSucceed(config.NewRegistry(store))
					at := arcKey.String()
					Expect(reg.Points(
						ctx,
						db,
						gorp.NewTarget(config.TableName(testType), key),
					)).To(Equal(map[channel.Key][]config.Point{
						1: {
							{Channel: 1, Address: at + "/a"},
							{Channel: 1, Address: at + "/c"},
						},
						2: {{Channel: 2, Address: at + "/b", Disabled: true}},
					}))
				},
			)

			DescribeTable("Should return no points for a holder that is not a config "+
				"record of a store",
				func(ctx SpecContext, table string) {
					store, key, _ := open(ctx, points)
					reg := MustSucceed(config.NewRegistry(store))
					Expect(
						reg.Points(ctx, db, gorp.NewTarget(table, key)),
					).To(BeEmpty())
				},
				Entry("another table", "schematic"),
				Entry("the table of a type with no store", config.TableName("other")),
				Entry("a table named after the type", testType),
			)

			It("Should return an error when no config has the key of the holder", func(
				ctx SpecContext,
			) {
				store, _, _ := open(ctx, points)
				reg := MustSucceed(config.NewRegistry(store))
				Expect(reg.Points(
					ctx,
					db,
					gorp.NewTarget(config.TableName(testType), uuid.New()),
				)).Error().To(MatchError(query.ErrNotFound))
			})

			It("Should return an error for a holder key that is not a UUID", func(
				ctx SpecContext,
			) {
				store, _, _ := open(ctx, points)
				reg := MustSucceed(config.NewRegistry(store))
				Expect(reg.Points(ctx, db, gorp.Target{
					Table: config.TableName(testType),
					Key:   "pump",
				})).Error().To(MatchError("invalid uuid"))
			})
		})
	})
})
