// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ethercat_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Module edits", func() {
	var (
		env    *racktestutil.Services
		svc    *ethercat.Service
		scales *scale.Service
		tasks  *tasktestutil.Tasks
		bus    master.Master
		// known has a serial number, and unknown has none.
		known, unknown slave.Slave
	)
	BeforeEach(func(ctx SpecContext) {
		env = racktestutil.OpenServices(ctx)
		scales = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: env.DB}))
		svc = MustOpen(ethercat.OpenService(ctx, ethercat.ServiceConfig{
			DB:     env.DB,
			Status: env.Status,
			Scale:  scales,
		}))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     env.DB,
			Status: env.Status,
			Rack:   env.Rack,
			Stores: svc.Stores(),
		}))
		bus = master.Master{
			Rack:      env.Rack.EmbeddedKey,
			Name:      "Bus",
			Interface: "eth0",
		}
		known = slave.Slave{Rack: bus.Rack, Name: "EL3102", Serial: 1001, VendorID: 2}
		unknown = slave.Slave{Rack: bus.Rack, Name: "EL1008", VendorID: 2}
		Expect(env.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.Masters.NewWriter(tx).Create(ctx, &bus); err != nil {
				return err
			}
			known.Master, unknown.Master = bus.Key, bus.Key
			w := svc.Slaves.NewWriter(tx)
			if err := w.Create(ctx, &known); err != nil {
				return err
			}
			return w.Create(ctx, &unknown)
		})).To(Succeed())
	})

	setMaster := func(ctx context.Context, path string, value any) {
		GinkgoHelper()
		Expect(env.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Masters.NewWriter(tx).Apply(ctx, bus.Key, master.NewSetAction(
				master.SetPayload{Path: []string{path}, Value: value},
			))
		})).To(Succeed())
	}
	setSlave := func(ctx context.Context, key slave.Key, path string, value any) {
		GinkgoHelper()
		Expect(env.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Slaves.NewWriter(tx).Apply(ctx, key, slave.NewSetAction(
				slave.SetPayload{Path: []string{path}, Value: value},
			))
		})).To(Succeed())
	}
	// create creates a task in store with one channel on the slave with key.
	create := func(
		ctx context.Context,
		store config.Store,
		key slave.Key,
		disabled bool,
	) task.Key {
		GinkgoHelper()
		return MustSucceed(tasks.Create(ctx, store, msgpack.EncodedJSON{
			"channels": []any{map[string]any{
				"type":       "entry",
				"key":        "a",
				"device":     key,
				"index":      0x6000,
				"sub_index":  1,
				"bit_length": 16,
				"data_type":  "int16",
				"disabled":   disabled,
			}},
		}))
	}
	hash := func(ctx context.Context, key task.Key) string {
		GinkgoHelper()
		var t task.Task
		Expect(tasks.NewRetrieve().
			Where(task.MatchKeys(key)).
			Entry(&t).
			Exec(ctx, env.DB)).To(Succeed())
		Expect(t.ConfigHash).ToNot(BeEmpty())
		return t.ConfigHash
	}

	It("Should change the config hash with the scale of an enabled channel", func(
		ctx SpecContext,
	) {
		key := MustSucceed(scaletestutil.Create(ctx, env.DB, scales, ""))
		createScaled := func(ctx context.Context, disabled bool) task.Key {
			GinkgoHelper()
			return MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"type":       "entry",
					"key":        "a",
					"device":     known.Key,
					"index":      0x6000,
					"sub_index":  1,
					"bit_length": 16,
					"data_type":  "int16",
					"scale":      key,
					"disabled":   disabled,
				}},
			}))
		}
		used, unused := createScaled(ctx, false), createScaled(ctx, true)
		before, beforeUnused := hash(ctx, used), hash(ctx, unused)
		Expect(scaletestutil.Set(ctx, env.DB, scales, key, 250, "curve", "slope")).
			To(Succeed())
		Expect(hash(ctx, used)).ToNot(Equal(before))
		Expect(hash(ctx, unused)).To(Equal(beforeUnused))
	})

	for _, kind := range []string{"read", "write"} {
		Context("On a "+kind+" task", func() {
			// The service opens after Ginkgo builds the tree.
			store := func() config.Store {
				if kind == "read" {
					return svc.Read
				}
				return svc.Write
			}

			It("Should change the config hash with the interface of the master", func(
				ctx SpecContext,
			) {
				key := create(ctx, store(), known.Key, false)
				before := hash(ctx, key)
				setMaster(ctx, "interface", "eth1")
				Expect(hash(ctx, key)).ToNot(Equal(before))
			})

			It("Should change the config hash with the identity of the module", func(
				ctx SpecContext,
			) {
				key := create(ctx, store(), known.Key, false)
				before := hash(ctx, key)
				setSlave(ctx, known.Key, "revision", 7)
				Expect(hash(ctx, key)).ToNot(Equal(before))
			})

			It("Should keep the config hash when the module or master is renamed", func(
				ctx SpecContext,
			) {
				key := create(ctx, store(), known.Key, false)
				before := hash(ctx, key)
				setSlave(ctx, known.Key, "name", "Renamed")
				setMaster(ctx, "name", "Renamed bus")
				Expect(hash(ctx, key)).To(Equal(before))
			})

			It("Should change the config hash with the bus position only of a module "+
				"with no serial number", func(ctx SpecContext) {
				setMaster(ctx, "slaves", []slave.Key{known.Key, unknown.Key})
				onKnown := create(ctx, store(), known.Key, false)
				onUnknown := create(ctx, store(), unknown.Key, false)
				beforeKnown, beforeUnknown := hash(ctx, onKnown), hash(ctx, onUnknown)
				setMaster(ctx, "slaves", []slave.Key{unknown.Key, known.Key})
				Expect(hash(ctx, onKnown)).To(Equal(beforeKnown))
				Expect(hash(ctx, onUnknown)).ToNot(Equal(beforeUnknown))
			})

			It("Should keep the config hash when the channel on the module is disabled",
				func(ctx SpecContext) {
					key := create(ctx, store(), known.Key, true)
					before := hash(ctx, key)
					setMaster(ctx, "interface", "eth1")
					setSlave(ctx, known.Key, "revision", 7)
					Expect(hash(ctx, key)).To(Equal(before))
				})
		})
	}

	It("Should change the config hash of a read task that only writes startup "+
		"parameters to the module", func(ctx SpecContext) {
		key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
			"startup_parameters": []any{
				map[string]any{"device": known.Key, "parameters": []any{}},
			},
		}))
		before := hash(ctx, key)
		setMaster(ctx, "interface", "eth1")
		Expect(hash(ctx, key)).ToNot(Equal(before))
	})

	Describe("TasksOnBus", func() {
		tasksOnBus := func(ctx context.Context, key slave.Key) ([]task.Key, error) {
			var keys []task.Key
			err := env.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
				keys, err = svc.TasksOnBus(ctx, snap, key)
				return err
			})
			return keys, err
		}

		It("Should return each task that uses a slave on the bus of the slave", func(
			ctx SpecContext,
		) {
			other := master.Master{Rack: bus.Rack, Name: "Other", Interface: "eth1"}
			away := slave.Slave{Rack: bus.Rack, Name: "EL2008", Serial: 7, VendorID: 2}
			Expect(env.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.Masters.NewWriter(tx).Create(ctx, &other); err != nil {
					return err
				}
				away.Master = other.Key
				return svc.Slaves.NewWriter(tx).Create(ctx, &away)
			})).To(Succeed())
			onKnown := create(ctx, svc.Read, known.Key, false)
			onUnknown := create(ctx, svc.Read, unknown.Key, true)
			onAway := create(ctx, svc.Read, away.Key, false)
			Expect(tasksOnBus(ctx, known.Key)).To(ConsistOf(onKnown, onUnknown))
			Expect(tasksOnBus(ctx, away.Key)).To(Equal([]task.Key{onAway}))
		})

		It("Should return a not found error for a slave that does not exist", func(
			ctx SpecContext,
		) {
			Expect(tasksOnBus(ctx, uuid.New())).Error().
				To(MatchError(query.ErrNotFound))
		})
	})
})
