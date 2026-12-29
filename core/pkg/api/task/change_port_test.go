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
	"math/rand/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apitask "github.com/synnaxlabs/synnax/pkg/api/task"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	ljdevice "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ChangePort", func() {
	var (
		u    user.User
		dev  ljdevice.Device
		chs  []channel.Channel
		read task.Task
	)
	BeforeEach(func(ctx SpecContext) {
		u = createUser(ctx)
		dev = ljdevice.Device{
			Rack:       svc.Rack.EmbeddedKey,
			Name:       "T7 " + uuid.New().String(),
			Serial:     rand.Uint32(),
			Connection: ljdevice.ConnectionUSB,
			Model:      ljdevice.ModelT7,
		}
		chs = make([]channel.Channel, 2)
		for i := range chs {
			chs[i] = channel.Channel{
				Name:     "c" + uuid.New().String()[:8],
				DataType: telem.Float32T,
				Virtual:  true,
			}
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.LabJack.Devices.NewWriter(tx).Create(ctx, &dev); err != nil {
				return err
			}
			if err := svc.Channel.NewWriter(tx).CreateMany(ctx, &chs); err != nil {
				return err
			}
			read = task.Task{
				Name: uuid.New().String(),
				Type: "labjack_read",
				Config: msgpack.EncodedJSON{
					"device": dev.Key.String(),
					"channels": []any{
						map[string]any{
							"key": "a", "type": "analog", "port": "AIN0",
							"channel": chs[0].Key(),
						},
						map[string]any{
							"key": "b", "type": "analog", "port": "AIN1",
							"channel": chs[1].Key(),
						},
					},
				},
			}
			return svc.Task.NewWriter(tx).Create(ctx, &read)
		})).To(Succeed())
	})
	allow := func(ctx SpecContext, action access.Action, ids ...resource.ID) {
		GinkgoHelper()
		for _, id := range ids {
			grant(ctx, action, u.ResourceID(), id)
		}
	}
	all := func(ctx SpecContext) {
		GinkgoHelper()
		allow(ctx, access.ActionRetrieve,
			resource.ID{Type: resource.TypeTask},
			resource.ID{Type: resource.TypeChannel},
			resource.ID{Type: resource.TypeLabjackDevice},
			resource.ID{Type: resource.TypeRack},
		)
		allow(ctx, access.ActionUpdate, resource.ID{Type: resource.TypeTask})
	}
	request := func(address string) apitask.ChangePortRequest {
		return apitask.ChangePortRequest{Changes: []move.Change{{
			Channel: chs[0].Key(), To: move.Spot{Address: address},
		}}}
	}
	port := func(ctx SpecContext) string {
		GinkgoHelper()
		var t task.Task
		Expect(svc.Task.NewRetrieve().
			Where(task.MatchKeys(read.Key)).
			Entry(&t).
			Exec(ctx, node.DB)).To(Succeed())
		var cfg struct {
			Channels []struct {
				Port string `json:"port"`
			} `json:"channels"`
		}
		Expect(t.Config.Unmarshal(&cfg)).To(Succeed())
		return cfg.Channels[0].Port
	}

	It("Should move a channel and return where it went", func(ctx SpecContext) {
		all(ctx)
		res := MustSucceed(changePort(AuthedCtx(ctx, u), request("AIN5")))
		Expect(res.Moved).To(HaveLen(1))
		Expect(res.Moved[0].To).To(Equal(move.Place{
			Device:     ljdevice.ResourceID(dev.Key),
			Address:    "AIN5",
			DeviceName: dev.Name,
			Task:       read.Key,
			TaskName:   read.Name,
		}))
		Expect(port(ctx)).To(Equal("AIN5"))
	})

	It("Should return the same answer for a dry run, and store nothing", func(
		ctx SpecContext,
	) {
		all(ctx)
		req := request("AIN5")
		req.DryRun = true
		planned := MustSucceed(changePort(AuthedCtx(ctx, u), req))
		Expect(port(ctx)).To(Equal("AIN0"))
		req.DryRun = false
		Expect(changePort(AuthedCtx(ctx, u), req)).To(Equal(planned))
	})

	It("Should swap only when the request says so", func(ctx SpecContext) {
		all(ctx)
		req := request("AIN1")
		Expect(changePort(AuthedCtx(ctx, u), req)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("AIN1 is taken by "+chs[1].Name)),
		))
		Expect(port(ctx)).To(Equal("AIN0"))
		req.Swap = true
		Expect(MustSucceed(changePort(AuthedCtx(ctx, u), req)).Moved).To(HaveLen(2))
		Expect(port(ctx)).To(Equal("AIN1"))
	})

	DescribeTable("Should deny a user without the rights to change the task",
		func(ctx SpecContext, dryRun bool) {
			allow(ctx, access.ActionRetrieve,
				resource.ID{Type: resource.TypeTask},
				resource.ID{Type: resource.TypeChannel},
				resource.ID{Type: resource.TypeLabjackDevice},
			)
			req := request("AIN5")
			req.DryRun = dryRun
			Expect(changePort(AuthedCtx(ctx, u), req)).Error().
				To(MatchError(access.ErrDenied))
			Expect(port(ctx)).To(Equal("AIN0"))
		},
		Entry("a move", false),
		Entry("a dry run", true),
	)

	It("Should deny a user who cannot retrieve the channel", func(ctx SpecContext) {
		allow(ctx, access.ActionRetrieve, resource.ID{Type: resource.TypeTask})
		allow(ctx, access.ActionUpdate, resource.ID{Type: resource.TypeTask})
		Expect(changePort(AuthedCtx(ctx, u), request("AIN5"))).Error().
			To(MatchError(access.ErrDenied))
	})

	It("Should name each record that a request names", func() {
		other := task.ResourceID(uuid.New())
		from, to := ljdevice.ResourceID(uuid.New()), ljdevice.ResourceID(uuid.New())
		key := MustSucceed(uuid.Parse(other.Key))
		Expect(apitask.ChangePortRequest{Changes: []move.Change{{
			Channel: chs[0].Key(),
			To:      move.Spot{Device: to},
			From:    &move.Spot{Device: from},
			Task:    &key,
		}}}.Named()).To(ConsistOf(
			channel.ResourceID(chs[0].Key()), from, to, other,
		))
		Expect(request("AIN5").Named()).To(ConsistOf(
			channel.ResourceID(chs[0].Key()),
		))
	})
})
