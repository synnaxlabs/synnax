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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Samples of a deleted project", func() {
	var (
		node   testutil.Node
		layer  *service.Layer
		stand  project.Project
		folder group.Group
		// keys are a channel at the top of stand, then a channel in folder.
		keys channel.Keys
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		layer = MustOpenContext(svclayer.Open(ctx, node))
		stand = project.Project{Name: "Stand 3"}
		var top, inFolder channel.Channel
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Project.NewWriter(tx).Create(ctx, &stand); err != nil {
				return err
			}
			folder = group.Group{
				Name:   "pressure",
				Scope:  resource.TypeChannel,
				Parent: new(project.ResourceID(stand.Key)),
			}
			if err := layer.Group.NewWriter(tx).Create(ctx, &folder); err != nil {
				return err
			}
			top = channel.Channel{
				Name:     "pt_01",
				DataType: telem.Float64T,
				Project:  &stand.Key,
			}
			inFolder = channel.Channel{
				Name:     "pt_02",
				DataType: telem.Float64T,
				Group:    &folder.Key,
			}
			w := layer.Channel.NewWriter(tx)
			if err := w.Create(ctx, &top); err != nil {
				return err
			}
			return w.Create(ctx, &inFolder)
		})).To(Succeed())
		keys = channel.Keys{top.Key(), inFolder.Key()}
		for _, k := range keys {
			w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
				Groups: []cesium.Group{{Keys: []cesium.ChannelKey{uint32(k)}}},
				Types: map[cesium.ChannelKey]telem.DataType{
					uint32(k): telem.Float64T,
				},
				Start: telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{w.Clocks()[0], uint32(k)},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(1, 2, 3),
					telem.NewSeriesV(1.0, 2.0, 3.0),
				},
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
	})
	deleteProject := func(ctx SpecContext) error {
		return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.Impact.Apply(
				ctx,
				tx,
				[]resource.ID{project.ResourceID(stand.Key)},
				impact.ApplyOptions{},
			)
			return err
		})
	}
	// stored returns the keys that storage holds and does not delete now.
	stored := func(g Gomega) []uint32 {
		live, err := node.Storage.TS.Keys()
		g.Expect(err).ToNot(HaveOccurred())
		return lo.FilterMap(live, func(k cesium.StoredKey, _ int) (uint32, bool) {
			return k.Key, !k.Deleted
		})
	}
	// dropped returns the channels whose storage delete has not finished.
	dropped := func(ctx SpecContext) channel.Keys {
		GinkgoHelper()
		var drops []channel.PendingDrop
		Expect(gorp.BindValues(
			gorp.NewRetrieve[uuid.UUID, *channel.PendingDrop](), &drops,
		).Exec(ctx, node.DB)).To(Succeed())
		return lo.FlatMap(drops, func(d channel.PendingDrop, _ int) []channel.Key {
			return d.Keys
		})
	}
	expectSamples := func(ctx SpecContext) {
		GinkgoHelper()
		for _, k := range keys {
			fr := MustSucceed(node.Storage.TS.Read(ctx, telem.TimeRangeMax, uint32(k)))
			Expect(fr.Get(uint32(k)).Series).To(HaveLen(1))
			Expect(fr.Get(uint32(k)).Series[0]).To(MatchSeriesDataV(1.0, 2.0, 3.0))
		}
	}

	It("Should delete the samples of each channel of the project", func(
		ctx SpecContext,
	) {
		expectSamples(ctx)
		StartRun(layer.Run)
		Expect(deleteProject(ctx)).To(Succeed())
		Expect(channelsExist(ctx, node.DB, layer, keys[0])).To(BeFalse())
		Expect(channelsExist(ctx, node.DB, layer, keys[1])).To(BeFalse())
		Eventually(stored).Should(BeEmpty())
		Eventually(dropped).WithArguments(ctx).Should(BeEmpty())
	})

	It("Should commit the storage delete that a crash leaves", func(ctx SpecContext) {
		// The layer does not run, so nothing deletes the storage.
		Expect(deleteProject(ctx)).To(Succeed())
		Expect(dropped(ctx)).To(ConsistOf(keys))
		expectSamples(ctx)
	})

	It("Should keep every record and sample while a writer holds a channel", func(
		ctx SpecContext,
	) {
		StartRun(layer.Run)
		w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
			ControlSubject: control.Subject{Key: "stand_3", Name: "stand_3"},
			Keys:           keys[1:],
			Start:          20 * telem.SecondTS,
			ArrivalTimed:   new(true),
		}))
		Expect(deleteProject(ctx)).To(MatchError(cesium.ErrOpen))
		Expect(MustSucceed(layer.Project.NewRetrieve().
			Where(project.MatchKeys(stand.Key)).
			Exists(ctx, node.DB))).To(BeTrue())
		Expect(MustSucceed(layer.Group.NewRetrieve().
			Where(group.MatchKeys(folder.Key)).
			Exists(ctx, node.DB))).To(BeTrue())
		Expect(channelsExist(ctx, node.DB, layer, keys...)).To(BeTrue())
		Expect(dropped(ctx)).To(BeEmpty())
		expectSamples(ctx)
		Expect(w.Close()).To(Succeed())
		Expect(deleteProject(ctx)).To(Succeed())
		Eventually(stored).Should(BeEmpty())
	})
})
