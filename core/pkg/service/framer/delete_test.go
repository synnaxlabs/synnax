// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	distnode "github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Channel delete", func() {
	create := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	createVirtual := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		return create(ctx, channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Int64T,
			Virtual:  true,
		})
	}
	open := func(ctx context.Context, key channel.Key) (*framer.Writer, error) {
		return node.Framer.OpenWriter(ctx, framer.WriterConfig{
			ControlSubject: testSubject,
			Keys:           channel.Keys{key},
			Start:          telem.SecondTS,
		})
	}
	// openAsync opens a writer on key in the background and returns the channel that
	// receives the error of the open, closing the writer when the open succeeds.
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

	It("Should refuse to delete a virtual channel that a writer holds", func(
		ctx SpecContext,
	) {
		virtual := createVirtual(ctx)
		w := MustSucceed(open(ctx, virtual.Key()))
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Delete(ctx, virtual.Key(), false)
		})).To(SatisfyAll(
			MatchError(cesium.ErrOpen),
			MatchError(fmt.Sprintf(
				"channel <%d>: cannot close channel because there are 1 unclosed "+
					"writers accessing it: %v",
				virtual.Key(),
				cesium.ErrOpen,
			)),
		))
		Expect(w.Close()).To(Succeed())
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Delete(ctx, virtual.Key(), false)
		})).To(Succeed())
	})

	It("Should delete a free channel that a writer holds", func(ctx SpecContext) {
		free := create(ctx, channel.Channel{
			Name:        UniqueChannelName(),
			DataType:    telem.Int64T,
			Virtual:     true,
			Leaseholder: distnode.KeyFree,
		})
		w := MustSucceed(open(ctx, free.Key()))
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Delete(ctx, free.Key(), false)
		})).To(Succeed())
		Expect(w.Close()).To(Succeed())
	})

	It("Should release the claim of a delete that rolls back", func(ctx SpecContext) {
		virtual := createVirtual(ctx)
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := channelSvc.NewWriter(tx).Delete(
				ctx,
				virtual.Key(),
				false,
			); err != nil {
				return err
			}
			return query.ErrNotFound
		})).To(MatchError(query.ErrNotFound))
		w := MustSucceed(open(ctx, virtual.Key()))
		Expect(w.Close()).To(Succeed())
	})

	It("Should open a writer that waits out a delete that rolls back", func(
		ctx SpecContext,
	) {
		virtual := createVirtual(ctx)
		tx := node.DB.OpenTx()
		Expect(channelSvc.NewWriter(tx).Delete(ctx, virtual.Key(), false)).
			To(Succeed())
		opened := openAsync(ctx, virtual.Key())
		Consistently(opened).ShouldNot(Receive())
		Expect(tx.Close()).To(Succeed())
		Eventually(opened).Should(Receive(BeNil()))
	})

	It("Should fail as not found a writer that waits out a delete that commits", func(
		ctx SpecContext,
	) {
		virtual := createVirtual(ctx)
		tx := node.DB.OpenTx()
		Expect(channelSvc.NewWriter(tx).Delete(ctx, virtual.Key(), false)).
			To(Succeed())
		opened := openAsync(ctx, virtual.Key())
		Consistently(opened).ShouldNot(Receive())
		Expect(tx.Commit(ctx)).To(Succeed())
		Expect(tx.Close()).To(Succeed())
		var err error
		Eventually(opened).Should(Receive(&err))
		Expect(err).To(SatisfyAll(
			MatchError(query.ErrNotFound),
			MatchError(ContainSubstring(fmt.Sprintf(
				"Channels with keys [%d] not found",
				virtual.Key(),
			))),
		))
	})
})
