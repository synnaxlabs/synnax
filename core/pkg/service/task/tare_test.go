// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task_test

import (
	"context"
	"math"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Tare", func() {
	var (
		db       *gorp.DB
		svc      *task.Service
		channels *gorp.Table[channel.Key, *channel.Channel]
		alerts   task.Task
	)
	tareOf := func(ch channel.Key, offset float64) task.Tare {
		return task.Tare{
			Channel: ch,
			Offset:  offset,
			Input:   "input",
			Time:    telem.TimeStamp(telem.Second),
		}
	}
	tare := func(
		ctx context.Context,
		key task.Key,
		tares []task.Tare,
		cleared ...channel.Key,
	) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Tare(ctx, key, tares, cleared)
		})
	}
	set := func(path []string, value any) task.Action {
		return task.NewSetAction(task.SetPayload{Path: path, Value: value})
	}
	apply := func(ctx context.Context, acts ...task.Action) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.NewWriter(tx).Apply(ctx, alerts.Key, acts...)
			return err
		})
	}
	retrieve := func(ctx context.Context, key task.Key) task.Task {
		GinkgoHelper()
		var res task.Task
		Expect(svc.NewRetrieve().
			Where(task.MatchKeys(key)).
			Entry(&res).
			Exec(ctx, db)).To(Succeed())
		return res
	}
	collect := func() *[]actions.Scoped[task.Key, task.Action] {
		GinkgoHelper()
		var frames []actions.Scoped[task.Key, task.Action]
		DeferCleanup(svc.OnAction(func(
			_ context.Context,
			f actions.Scoped[task.Key, task.Action],
		) {
			frames = append(frames, f)
		}))
		return &frames
	}
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		stat := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		racks := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    1,
			Status:     stat,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roles)),
		}))
		secrets := secrettestutil.OpenService(ctx, db)
		createRoutingKeys(ctx, db, secrets, routingKey1, routingKey2)
		pd := MustOpen(pagerduty.OpenService(ctx, pagerduty.ServiceConfig{
			DB:     db,
			Secret: secrets,
			Rack:   secrettestutil.CoreRack,
		}))
		channels = MustOpen(
			gorp.OpenTable(ctx, gorp.TableConfig[channel.Key, *channel.Channel]{
				DB:   db,
				Name: "channel",
			}),
		)
		for k := range channel.Key(3) {
			Expect(channels.NewCreate().
				Entry(&channel.Channel{RawKey: k + 1, Handle: "ch"}).
				Exec(ctx, db)).To(Succeed())
		}
		svc = MustOpen(task.OpenService(ctx, task.ServiceConfig{
			DB:      db,
			Rack:    racks,
			Status:  stat,
			ImEx:    imex.NewService(),
			Configs: MustSucceed(config.NewRegistry(pd.Stores()...)),
		}))
		alerts = task.Task{
			Type:   testType,
			Rack:   new(racks.EmbeddedKey),
			Name:   "Alerts",
			Config: msgpack.EncodedJSON{"routing_key": routingKey1},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &alerts)
		})).To(Succeed())
		Expect(tare(ctx, alerts.Key, []task.Tare{tareOf(1, 1), tareOf(2, 2)})).
			To(Succeed())
	})

	It("Should replace, add, and clear the tares of channels", func(ctx SpecContext) {
		Expect(tare(
			ctx,
			alerts.Key,
			[]task.Tare{tareOf(2, -2.5), tareOf(3, 3)},
			1,
		)).To(Succeed())
		stored := retrieve(ctx, alerts.Key)
		Expect(stored.Tares).To(Equal([]task.Tare{tareOf(2, -2.5), tareOf(3, 3)}))
		Expect(stored.ConfigHash).To(Equal(alerts.ConfigHash))
	})

	It("Should broadcast a set of the tares", func(ctx SpecContext) {
		frames := collect()
		Expect(tare(ctx, alerts.Key, nil, 1)).To(Succeed())
		Expect(*frames).To(HaveLen(1))
		Expect((*frames)[0].Key).To(Equal(alerts.Key))
		Expect((*frames)[0].Actions).To(Equal([]task.Action{
			set([]string{"tares"}, []task.Tare{tareOf(2, 2)}),
		}))
	})

	It("Should broadcast nothing when no tare changes", func(ctx SpecContext) {
		frames := collect()
		Expect(tare(ctx, alerts.Key, []task.Tare{tareOf(1, 1)}, 3)).To(Succeed())
		Expect(*frames).To(BeEmpty())
	})

	It("Should keep the tares through an edit of the task", func(ctx SpecContext) {
		Expect(apply(
			ctx,
			set([]string{"name"}, "Renamed"),
			set([]string{"config", "routing_key"}, routingKey2),
		)).To(Succeed())
		stored := retrieve(ctx, alerts.Key)
		Expect(stored.Name).To(Equal("Renamed"))
		Expect(stored.ConfigHash).ToNot(Equal(alerts.ConfigHash))
		Expect(stored.Tares).To(Equal([]task.Tare{tareOf(1, 1), tareOf(2, 2)}))
	})

	It("Should refuse an action that sets the tares", func(ctx SpecContext) {
		Expect(apply(ctx, set([]string{"tares"}, []task.Tare{}))).
			To(MatchError(validate.ErrValidation))
		Expect(retrieve(ctx, alerts.Key).Tares).To(HaveLen(2))
	})

	It("Should create a copy of the task with no tares", func(ctx SpecContext) {
		copied := retrieve(ctx, alerts.Key)
		copied.Key, copied.Name, copied.Handle = uuid.New(), "Copy", ""
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &copied)
		})).To(Succeed())
		Expect(copied.Tares).To(BeEmpty())
		Expect(retrieve(ctx, copied.Key).Tares).To(BeEmpty())
	})

	It("Should drop the tare of a deleted channel, and send that", func(
		ctx SpecContext,
	) {
		frames := collect()
		Expect(channels.NewDelete().
			Where(gorp.MatchKeys[channel.Key, *channel.Channel](1)).
			Exec(ctx, db)).To(Succeed())
		left := []task.Tare{tareOf(2, 2)}
		Expect(retrieve(ctx, alerts.Key).Tares).To(Equal(left))
		Expect(*frames).To(HaveLen(1))
		Expect((*frames)[0].Key).To(Equal(alerts.Key))
		Expect((*frames)[0].Actions).To(ContainElement(set([]string{"tares"}, left)))
	})

	It("Should refuse the tare of a channel that does not exist", func(
		ctx SpecContext,
	) {
		Expect(tare(ctx, alerts.Key, []task.Tare{tareOf(9, 1)})).
			To(MatchError(validate.ErrValidation))
		Expect(retrieve(ctx, alerts.Key).Tares).To(HaveLen(2))
	})

	It("Should refuse an offset that is not finite", func(ctx SpecContext) {
		err := tare(ctx, alerts.Key, []task.Tare{tareOf(1, math.NaN())})
		Expect(err).To(MatchError(validate.ErrValidation))
		Expect(errorPaths(err)).To(ConsistOf([][]string{{"tares", "0", "offset"}}))
		Expect(retrieve(ctx, alerts.Key).Tares).To(HaveLen(2))
	})

	It("Should return not found for a missing task", func(ctx SpecContext) {
		Expect(tare(ctx, uuid.New(), []task.Tare{tareOf(1, 1)})).
			To(MatchError(query.ErrNotFound))
	})
})
