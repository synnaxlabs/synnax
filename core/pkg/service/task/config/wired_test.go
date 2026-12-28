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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/wiring"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Wired", func() {
	type wiringFunc = func(
		context.Context, gorp.Snapshot, *arctask.Config,
	) ([]wiring.Slot, error)
	type serviceConfig = config.ServiceConfig[arctask.Config, *arctask.Config]
	open := func(
		ctx SpecContext, wired wiringFunc, cfgs ...serviceConfig,
	) *config.Service[arctask.Config, *arctask.Config] {
		GinkgoHelper()
		return MustOpen(config.OpenService(ctx, append([]serviceConfig{{
			DB:            db,
			Type:          testType,
			Ladder:        arcversions.ConfigLadder,
			SetEntryKey:   (*arctask.Config).SetKey,
			PatchEntry:    (*arctask.Config).Patch,
			HashEntry:     (*arctask.Config).HashContent,
			ValidateEntry: (*arctask.Config).Validate,
			Wiring:        wired,
		}}, cfgs...)...))
	}
	create := func(ctx SpecContext, store config.Store) uuid.UUID {
		GinkgoHelper()
		tasks := MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     db,
			Stores: []config.Store{store},
		}))
		return MustSucceed(tasks.Create(ctx, store, msgpack.EncodedJSON{
			"arc_key": uuid.New(),
		}))
	}
	// wired returns one slot whose channel the device holds, and one whose device holds
	// another channel. Their places start with the Arc key of c.
	wired := func(
		_ context.Context, _ gorp.Snapshot, c *arctask.Config,
	) ([]wiring.Slot, error) {
		at := c.ArcKey.String()
		return []wiring.Slot{
			{Place: at + "/a", Channel: 1, Wired: []channel.Key{1}},
			{Place: at + "/b", Channel: 2, Wired: []channel.Key{3}},
		}, nil
	}
	none := func(
		context.Context, gorp.Snapshot, *arctask.Config,
	) ([]wiring.Slot, error) {
		return nil, nil
	}

	Describe("Service.Wired", func() {
		It("Should return the fields that the devices of the config cover", func(
			ctx SpecContext,
		) {
			store := open(ctx, wired)
			Expect(store.Wired(ctx, db, create(ctx, store))).
				To(HaveExactElements(HaveField("Place", HaveSuffix("/a"))))
		})

		It("Should return none for a config that does not exist", func(
			ctx SpecContext,
		) {
			Expect(open(ctx, wired).Wired(ctx, db, uuid.New())).To(BeEmpty())
		})

		It("Should return none for a type that has no wiring", func(ctx SpecContext) {
			store := open(ctx, nil)
			Expect(store.Wired(ctx, db, create(ctx, store))).To(BeEmpty())
		})

		It("Should return the error of the wiring", func(ctx SpecContext) {
			failure := errors.New("no device")
			store := open(ctx, func(
				context.Context, gorp.Snapshot, *arctask.Config,
			) ([]wiring.Slot, error) {
				return nil, failure
			})
			Expect(store.Wired(ctx, db, create(ctx, store))).Error().
				To(MatchError(failure))
		})
	})

	Describe("NewWiredFunc", func() {
		It("Should ask the store of the type", func(ctx SpecContext) {
			store := open(ctx, wired)
			key := create(ctx, store)
			find := config.NewWiredFunc(store)
			Expect(find(ctx, db, testType, key)).To(HaveLen(1))
			Expect(find(ctx, db, "no_such_type", key)).To(BeEmpty())
		})
	})

	Describe("Decoded.Import", func() {
		// importFile imports a file that holds the field "held" as empty, and leaves
		// out the field "gone". The device holds channel 2 for "held", and channel 1
		// for "gone" when fills is true.
		importFile := func(ctx SpecContext, tree, fills bool) (
			unwired []wiring.Slot, set []channel.Key,
		) {
			GinkgoHelper()
			slot := func(place string, held ...channel.Key) wiring.Slot {
				return wiring.Slot{
					Place: place,
					Path:  []string{place},
					Wired: held,
					Set:   func(key channel.Key) { set = append(set, key) },
				}
			}
			store := open(ctx, func(
				context.Context, gorp.Snapshot, *arctask.Config,
			) ([]wiring.Slot, error) {
				if fills {
					return []wiring.Slot{slot("gone", 1), slot("held", 2)}, nil
				}
				return []wiring.Slot{slot("gone"), slot("held", 2)}, nil
			})
			decoded := MustSucceed(store.Decode(
				ctx, arcversions.Latest, msgpack.EncodedJSON{"held": 0},
			))
			_, unwired = MustSucceed2(decoded.Import(
				ctx, db, "Tank farm", imex.ImportOptions{Tree: tree},
			))
			return unwired, set
		}

		It("Should fill only the field that the file leaves out", func(
			ctx SpecContext,
		) {
			unwired, set := importFile(ctx, true, true)
			Expect(unwired).To(BeEmpty())
			Expect(set).To(Equal([]channel.Key{1}))
		})

		It("Should return a field that the file leaves out and no device fills", func(
			ctx SpecContext,
		) {
			unwired, set := importFile(ctx, true, false)
			Expect(unwired).To(HaveExactElements(HaveField("Place", "gone")))
			Expect(set).To(BeEmpty())
		})

		It("Should fill no field of a file that is not of a tree", func(
			ctx SpecContext,
		) {
			unwired, set := importFile(ctx, false, true)
			Expect(unwired).To(BeEmpty())
			Expect(set).To(BeEmpty())
		})

		It("Should return no field with the error of a later step", func(
			ctx SpecContext,
		) {
			errMove := errors.New("no move")
			read := channel.Key(1)
			decoded := MustSucceed(open(ctx, func(
				context.Context, gorp.Snapshot, *arctask.Config,
			) ([]wiring.Slot, error) {
				return []wiring.Slot{{Place: "gone", Path: []string{"gone"}}}, nil
			}, serviceConfig{
				// The targets of an entry that migrates move after the import fills it.
				MigrateEntry: func(
					context.Context, gorp.Tx, msgpack.EncodedJSON, *arctask.Config,
				) error {
					return nil
				},
				InlineReads: func(*arctask.Config) []*channel.Key {
					return []*channel.Key{&read}
				},
			}).Decode(
				ctx, arcversions.ConfigLadder.First-1, msgpack.EncodedJSON{},
			))
			Expect(decoded.Import(ctx, db, "Tank farm", imex.ImportOptions{
				Tree: true,
				Move: func(
					context.Context, gorp.Tx, uint8, []gorp.Target,
				) (map[gorp.Target]gorp.Target, error) {
					return nil, errMove
				},
			})).Error().To(MatchError(errMove))
		})

		It("Should import a config whose devices hold no wiring", func(
			ctx SpecContext,
		) {
			decoded := MustSucceed(open(ctx, none).Decode(
				ctx, arcversions.Latest, msgpack.EncodedJSON{},
			))
			_, unwired := MustSucceed2(decoded.Import(
				ctx, db, "Tank farm", imex.ImportOptions{Tree: true},
			))
			Expect(unwired).To(BeEmpty())
		})
	})
})
