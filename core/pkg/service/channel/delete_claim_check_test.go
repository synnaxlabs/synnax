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
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Delete claims", func() {
	var (
		node  testutil.Node
		chSvc *channel.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		chSvc = openService(ctx, node)
		// Each commit's delivery waits for the one before it while a reader observes.
		DeferCleanup(node.DB.Observe().OnChange(func(context.Context, gorp.Commit) {}))
	})
	create := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		ch.Name = channeltestutil.UniqueChannelName()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return chSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	createVirtual := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		return create(ctx, channel.Channel{DataType: telem.Int64T, Virtual: true})
	}
	open := func(ctx context.Context, key channel.Key) (*framer.Writer, error) {
		return node.Framer.OpenWriter(ctx, framer.WriterConfig{
			ControlSubject: control.Subject{Key: "holder", Name: "holder"},
			Keys:           channel.Keys{key},
			Start:          telem.SecondTS,
		})
	}
	// openAsync opens a writer on key in the background. The returned channel receives
	// the error of the open, or of the close that follows it.
	openAsync := func(ctx context.Context, key channel.Key) <-chan error {
		opened := make(chan error, 1)
		go func() {
			w, err := open(context.WithoutCancel(ctx), key)
			if err == nil {
				err = w.Close()
			}
			opened <- err
		}()
		return opened
	}
	refusedOpen := func(key channel.Key) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(cesium.ErrOpen),
			MatchError(ContainSubstring(fmt.Sprintf("channel <%d>", key))),
		)
	}
	exists := func(ctx SpecContext, keys ...channel.Key) {
		GinkgoHelper()
		Expect(chSvc.NewRetrieve().
			Where(channel.MatchKeys(keys...)).
			Exists(ctx, node.DB)).To(BeTrue())
	}
	// A stored channel is in Cesium only through its data, so each spec that checks
	// the storage of an index writes these stamps to it and reads them back.
	indexStamps := telem.NewSeriesSecondsTSV(1, 2)
	writeStamps := func(ctx SpecContext, ch channel.Channel) {
		GinkgoHelper()
		key := cesium.ChannelKey(ch.Key())
		Expect(commitFrame(
			ctx,
			node.Storage.TS,
			key,
			telem.SecondTS,
			telem.UnaryFrame(key, indexStamps),
		)).To(Succeed())
	}
	keptStamps := func(ctx SpecContext, ch channel.Channel) {
		GinkgoHelper()
		key := cesium.ChannelKey(ch.Key())
		fr := MustSucceed(node.Storage.TS.Read(ctx, telem.TimeRangeMax, key))
		Expect(DataOf(fr.Get(key))).To(Equal(indexStamps.Data))
	}

	It("Should keep the storage of a stored channel when the commit of its delete "+
		"fails on a virtual channel that a writer holds", func(ctx SpecContext) {
		stored := create(
			ctx,
			channel.Channel{DataType: telem.TimestampT, IsIndex: true},
		)
		writeStamps(ctx, stored)
		virtual := createVirtual(ctx)
		w := MustSucceed(open(ctx, virtual.Key()))
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			Expect(chSvc.NewWriter(tx).DeleteManyByNames(
				ctx,
				[]string{stored.Name, virtual.Name},
				false,
			)).To(Succeed())
			return nil
		})).To(refusedOpen(virtual.Key()))
		exists(ctx, stored.Key(), virtual.Key())
		keptStamps(ctx, stored)
		Expect(w.Close()).To(Succeed())
	})

	It("Should keep the storage of a stored channel when a later Delete in its "+
		"transaction fails the commit on a virtual channel that a writer holds",
		func(ctx SpecContext) {
			stored := create(
				ctx,
				channel.Channel{DataType: telem.TimestampT, IsIndex: true},
			)
			writeStamps(ctx, stored)
			virtual := createVirtual(ctx)
			w := MustSucceed(open(ctx, virtual.Key()))
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				Expect(chSvc.NewWriter(tx).Delete(ctx, stored.Key(), false)).
					To(Succeed())
				Expect(chSvc.NewWriter(tx).Delete(ctx, virtual.Key(), false)).
					To(Succeed())
				return nil
			})).To(refusedOpen(virtual.Key()))
			exists(ctx, stored.Key(), virtual.Key())
			keptStamps(ctx, stored)
			Expect(w.Close()).To(Succeed())
		})

	It("Should release the claim of a delete when a later delete fails the commit",
		func(ctx SpecContext) {
			free, held := createVirtual(ctx), createVirtual(ctx)
			w := MustSucceed(open(ctx, held.Key()))
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				Expect(chSvc.NewWriter(tx).Delete(ctx, free.Key(), false)).To(Succeed())
				Expect(chSvc.NewWriter(tx).Delete(ctx, held.Key(), false)).To(Succeed())
				return nil
			})).To(refusedOpen(held.Key()))
			Eventually(openAsync(ctx, free.Key())).Should(Receive(BeNil()))
			exists(ctx, free.Key(), held.Key())
			Expect(w.Close()).To(Succeed())
		})

	It("Should claim nothing in the commit of a transaction whose delete the guard "+
		"refused", func(ctx SpecContext) {
		virtual := createVirtual(ctx)
		builtin := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.Int64T,
			Virtual:  true,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return chSvc.NewWriter(tx).Declare(ctx, &builtin)
		})).To(Succeed())
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			Expect(chSvc.NewWriter(tx).DeleteManyByNames(
				ctx,
				[]string{virtual.Name, builtin.Name},
				false,
			)).To(MatchError(ContainSubstring("can't delete built-in channel")))
			gorp.BeforeCommit(tx, func(context.Context) error {
				Eventually(openAsync(ctx, virtual.Key())).Should(Receive(BeNil()))
				return nil
			})
			return nil
		})).To(Succeed())
		exists(ctx, virtual.Key(), builtin.Key())
	})

	It("Should fail the commit, not the Delete call, when a writer opens on the "+
		"channel between the two", func(ctx SpecContext) {
		virtual := createVirtual(ctx)
		type opened struct {
			w   *framer.Writer
			err error
		}
		var o opened
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			Expect(chSvc.NewWriter(tx).Delete(ctx, virtual.Key(), false)).To(Succeed())
			opens := make(chan opened, 1)
			go func() {
				w, err := open(context.WithoutCancel(ctx), virtual.Key())
				opens <- opened{w: w, err: err}
			}()
			Eventually(opens).Should(Receive(&o))
			Expect(o.err).ToNot(HaveOccurred())
			return nil
		})).To(refusedOpen(virtual.Key()))
		exists(ctx, virtual.Key())
		Expect(o.w.Close()).To(Succeed())
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return chSvc.NewWriter(tx).Delete(ctx, virtual.Key(), false)
		})).To(Succeed())
		Expect(open(ctx, virtual.Key())).Error().To(SatisfyAll(
			MatchError(query.ErrNotFound),
			MatchError(ContainSubstring(fmt.Sprintf("%d", virtual.Key()))),
		))
	})
})
