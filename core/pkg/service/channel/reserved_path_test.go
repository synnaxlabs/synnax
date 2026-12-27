// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("The path time", func() {
	var (
		db  *gorp.DB
		svc *channel.Service
		rig group.Group
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		cfg, groupSvc := serviceConfig(ctx, node, db)
		svc = MustOpen(channel.OpenService(ctx, cfg))
		rig = MustSucceed(groupSvc.CreateOrRetrieve(ctx, "Rig", resource.TypeChannel))
	})
	write := func(ctx SpecContext, f func(channel.Writer) error) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error { return f(svc.NewWriter(tx)) })
	}
	create := func(ctx SpecContext, name string, g *group.Key) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    g,
		}
		Expect(write(ctx, func(w channel.Writer) error { return w.Create(ctx, &ch) })).
			To(Succeed())
		return ch
	}
	stored := func(ctx SpecContext, key channel.Key) channel.Channel {
		GinkgoHelper()
		var ch channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(key)).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
		return ch
	}
	refused := func(path string) OmegaMatcher {
		return SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"%s: 'time' is the time of the samples in a write", path,
			)),
		)
	}

	It("Should refuse a new channel at the top level", func(ctx SpecContext) {
		channels := []channel.Channel{
			{Name: UniqueChannelName(), DataType: telem.Float32T, Virtual: true},
			{Name: "time", DataType: telem.Float32T, Virtual: true},
		}
		Expect(write(ctx, func(w channel.Writer) error {
			return w.CreateMany(ctx, &channels)
		})).To(refused("1.name"))
	})

	It("Should take the name in a folder", func(ctx SpecContext) {
		ch := create(ctx, "time", &rig.Key)
		Expect(stored(ctx, ch.Key()).Name).To(Equal("time"))
	})

	It("Should refuse a rename to it", func(ctx SpecContext) {
		ch := create(ctx, UniqueChannelName(), nil)
		Expect(write(ctx, func(w channel.Writer) error {
			return w.Rename(ctx, ch.Key(), "time", false)
		})).To(refused("0.name"))
		Expect(write(ctx, func(w channel.Writer) error {
			_, err := w.Apply(
				ctx,
				ch.Key(),
				channel.NewRenameAction(channel.RenamePayload{Name: "time"}),
			)
			return err
		})).To(refused("0.name"))
		Expect(stored(ctx, ch.Key()).Name).To(Equal(ch.Name))
	})

	It("Should refuse a move of the name out of a folder", func(ctx SpecContext) {
		ch := create(ctx, "time", &rig.Key)
		Expect(write(ctx, func(w channel.Writer) error {
			return w.SetGroup(ctx, nil, ch.Key())
		})).To(refused("0.name"))
		Expect(stored(ctx, ch.Key()).Group).To(HaveValue(Equal(rig.Key)))
	})

	It("Should keep it for a stored channel", func(ctx SpecContext) {
		ch := create(ctx, UniqueChannelName(), nil)
		ch.Name = "time"
		Expect(gorp.WrapWriter[channel.Key, *channel.Channel](db).Set(ctx, &ch)).
			To(Succeed())
		again := channel.Channel{Name: "time", DataType: telem.Float32T, Virtual: true}
		Expect(write(ctx, func(w channel.Writer) error {
			return w.Create(ctx, &again, channel.RetrieveIfNameExists())
		})).To(Succeed())
		Expect(again.Key()).To(Equal(ch.Key()))
		Expect(write(ctx, func(w channel.Writer) error {
			return w.Rename(ctx, ch.Key(), "time", false)
		})).To(Succeed())
		Expect(stored(ctx, ch.Key()).Name).To(Equal("time"))
	})
})
