// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Delete token name checks", Ordered, ContinueOnFailure, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
	})

	createChannel := func(ctx SpecContext) resource.ID {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return channel.ResourceID(ch.Key())
	}
	createTask := func(ctx SpecContext) resource.ID {
		GinkgoHelper()
		ch := MustSucceed(channel.ParseKey(createChannel(ctx).Key))
		dev := modbustestutil.NewServer(layer.Rack.EmbeddedKey)
		tsk := task.Task{
			Name: UniqueChannelName(),
			Type: "modbus_read",
			Config: msgpack.EncodedJSON{
				"device": dev.Key,
				"channels": []any{map[string]any{
					"type":    "coil",
					"key":     "coil-1",
					"channel": ch,
				}},
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Modbus.Servers.NewWriter(tx).Create(ctx, &dev); err != nil {
				return err
			}
			return layer.Task.NewWriter(tx).Create(ctx, &tsk)
		})).To(Succeed())
		return task.ResourceID(tsk.Key)
	}
	// rename renames the channel or task id to name, as another viewer does.
	rename := func(ctx SpecContext, id resource.ID, name string) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if id.Type == resource.TypeChannel {
				key := MustSucceed(channel.ParseKey(id.Key))
				return layer.Channel.NewWriter(tx).Rename(ctx, key, name, false)
			}
			key := MustSucceed(task.KeysFromResourceIDs([]resource.ID{id}))[0]
			_, err := layer.Task.NewWriter(tx).Apply(
				ctx,
				key,
				task.NewSetAction(task.SetPayload{Path: []string{"name"}, Value: name}),
			)
			return err
		})).To(Succeed())
	}
	nameOf := func(ctx SpecContext, id resource.ID) string {
		GinkgoHelper()
		return MustSucceed(layer.Resource.Names(ctx, db, []resource.ID{id}))[0]
	}
	plan := func(ctx SpecContext, ids []resource.ID) impact.Plan {
		GinkgoHelper()
		return MustSucceed(layer.Impact.Plan(ctx, db, ids, impact.PlanOptions{}))
	}
	apply := func(ctx SpecContext, ids []resource.ID, token string) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.Impact.Apply(ctx, tx, ids, impact.ApplyOptions{
				Token: token,
			})
			return err
		})
	}
	stopping := func(ctx SpecContext, ids []resource.ID, token string) []resource.ID {
		GinkgoHelper()
		return MustSucceed(layer.Impact.Stopping(ctx, db, ids, impact.ApplyOptions{
			Token: token,
		}))
	}
	// expectStale expects the apply of the delete of ids with the token of planned to
	// fail with the plan as it is now, and to delete nothing.
	expectStale := func(ctx SpecContext, ids []resource.ID, planned impact.Plan) {
		GinkgoHelper()
		changed := MustBeOk(errors.AsType[impact.PlanChangedError](
			apply(ctx, ids, planned.Token),
		))
		Expect(changed.Plan.Token).ToNot(Equal(planned.Token))
		Expect(changed.Plan).To(Equal(plan(ctx, ids)))
		for _, id := range ids {
			Expect(nameOf(ctx, id)).ToNot(BeEmpty())
		}
	}

	DescribeTable("Should apply with the old token when another viewer renames a "+
		"record and back",
		func(ctx SpecContext, create func(SpecContext) resource.ID) {
			id := create(ctx)
			ids := []resource.ID{id}
			name := nameOf(ctx, id)
			planned := plan(ctx, ids)
			rename(ctx, id, UniqueChannelName())
			rename(ctx, id, name)
			Expect(plan(ctx, ids).Token).To(Equal(planned.Token))
			Expect(apply(ctx, ids, planned.Token)).To(Succeed())
			Expect(nameOf(ctx, id)).To(BeEmpty())
		},
		Entry("a channel", createChannel),
		Entry("a task", createTask),
	)

	DescribeTable("Should refuse a stale token when another viewer swaps the names "+
		"of two records",
		func(ctx SpecContext, create func(SpecContext) resource.ID) {
			a, b := create(ctx), create(ctx)
			ids := []resource.ID{a, b}
			aName, bName := nameOf(ctx, a), nameOf(ctx, b)
			planned := plan(ctx, ids)
			rename(ctx, a, UniqueChannelName())
			rename(ctx, b, aName)
			rename(ctx, a, bName)
			expectStale(ctx, ids, planned)
		},
		Entry("two channels", createChannel),
		Entry("two tasks", createTask),
	)

	It("Should refuse a stale token when another viewer renames the task of a "+
		"channel and task delete", func(ctx SpecContext) {
		ids := []resource.ID{createChannel(ctx), createTask(ctx)}
		planned := plan(ctx, ids)
		rename(ctx, ids[1], UniqueChannelName())
		expectStale(ctx, ids, planned)
	})

	It("Should list a task to stop for the old token after a rename and back", func(
		ctx SpecContext,
	) {
		id := createTask(ctx)
		ids := []resource.ID{id}
		name := nameOf(ctx, id)
		planned := plan(ctx, ids)
		Expect(stopping(ctx, ids, planned.Token)).To(Equal(ids))
		rename(ctx, id, UniqueChannelName())
		rename(ctx, id, name)
		Expect(stopping(ctx, ids, planned.Token)).To(Equal(ids))
	})

	DescribeTable("Should list nothing to stop for a stale token",
		func(ctx SpecContext, change func(SpecContext, resource.ID)) {
			id := createTask(ctx)
			ids := []resource.ID{id}
			planned := plan(ctx, ids)
			change(ctx, id)
			Expect(stopping(ctx, ids, planned.Token)).To(BeEmpty())
		},
		Entry("when another viewer renames the task",
			func(ctx SpecContext, id resource.ID) {
				rename(ctx, id, UniqueChannelName())
			},
		),
		Entry("when another viewer deletes the task",
			func(ctx SpecContext, id resource.ID) {
				key := MustSucceed(task.KeysFromResourceIDs([]resource.ID{id}))[0]
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Task.NewWriter(tx).Delete(ctx, key, false)
				})).To(Succeed())
			},
		),
	)

	It("Should refuse the old token of a channel that another viewer deletes", func(
		ctx SpecContext,
	) {
		id := createChannel(ctx)
		ids := []resource.ID{id}
		planned := plan(ctx, ids)
		key := MustSucceed(channel.ParseKey(id.Key))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, key, false)
		})).To(Succeed())
		changed := MustBeOk(errors.AsType[impact.PlanChangedError](
			apply(ctx, ids, planned.Token),
		))
		Expect(changed.Plan).To(Equal(plan(ctx, ids)))
	})

	It("Should refuse the old token of a task that another viewer deletes after "+
		"the stop", func(ctx SpecContext) {
		id := createTask(ctx)
		ids := []resource.ID{id}
		planned := plan(ctx, ids)
		Expect(stopping(ctx, ids, planned.Token)).To(Equal(ids))
		Expect(layer.Impact.Stop(ctx, ids)).To(Succeed())
		key := MustSucceed(task.KeysFromResourceIDs([]resource.ID{id}))[0]
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Task.NewWriter(tx).Delete(ctx, key, false)
		})).To(Succeed())
		changed := MustBeOk(errors.AsType[impact.PlanChangedError](
			apply(ctx, ids, planned.Token),
		))
		Expect(changed.Plan).To(Equal(plan(ctx, ids)))
	})
})
