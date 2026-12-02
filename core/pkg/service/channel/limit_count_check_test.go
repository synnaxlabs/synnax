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
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// These specs read the count of the channel limit through the limit itself: with a
// limit of one channel, a create succeeds only when the count holds no channel.
var _ = Describe("Channel limit count", func() {
	var (
		node  testutil.Node
		chSvc *channel.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		chSvc = openService(ctx, node, channel.ServiceConfig{Limit: fixedLimit(1)})
	})
	newIndex := func() channel.Channel {
		return channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
	}
	create := func(ctx context.Context, ch *channel.Channel) error {
		return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return chSvc.NewWriter(tx).Create(ctx, ch)
		})
	}
	limitExceeded := MatchError(ContainSubstring("channel limit exceeded"))

	It("Should keep counting a stored channel when a later Delete in its "+
		"transaction fails the commit on a virtual channel that a writer holds",
		func(ctx SpecContext) {
			stored := newIndex()
			Expect(create(ctx, &stored)).To(Succeed())
			virtual := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}
			Expect(create(ctx, &virtual)).To(Succeed())
			w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				ControlSubject: control.Subject{Key: "holder", Name: "holder"},
				Keys:           channel.Keys{virtual.Key()},
				Start:          telem.SecondTS,
			}))
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				w := chSvc.NewWriter(tx)
				Expect(w.Delete(ctx, stored.Key(), false)).To(Succeed())
				Expect(w.Delete(ctx, virtual.Key(), false)).To(Succeed())
				return nil
			})).To(MatchError(cesium.ErrOpen))
			Expect(w.Close()).To(Succeed())
			next := newIndex()
			Expect(create(ctx, &next)).To(limitExceeded)
		})

	It("Should commit no more channels than the limit when two transactions create "+
		"at the limit at once", func(ctx SpecContext) {
		// Each transaction waits up to 200 ms for the other to create before it
		// commits, so two creates that can run at once do.
		var created atomic.Int32
		both := make(chan struct{})
		results := make(chan error, 2)
		for range 2 {
			go func() {
				defer GinkgoRecover()
				results <- node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					ch := newIndex()
					if err := chSvc.NewWriter(tx).Create(ctx, &ch); err != nil {
						return err
					}
					if created.Add(1) == 2 {
						close(both)
					}
					select {
					case <-both:
					case <-time.After(200 * time.Millisecond):
					}
					return nil
				})
			}()
		}
		errs := make([]error, 0, 2)
		for range 2 {
			errs = append(errs, <-results)
		}
		Expect(errs).To(ContainElement(BeNil()))
		Expect(errs).To(ContainElement(limitExceeded), "both creates committed")
		next := newIndex()
		Expect(create(ctx, &next)).To(limitExceeded)
	})

	It("Should let a channel be deleted, and free its place in the count, after a "+
		"commit that would make it a built-in fails", func(ctx SpecContext) {
		ch := newIndex()
		Expect(create(ctx, &ch)).To(Succeed())
		rollback := errors.New("rollback")
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			builtIn := channel.Channel{
				Name:     ch.Name,
				DataType: ch.DataType,
				IsIndex:  true,
			}
			if err := chSvc.NewWriter(tx).Declare(ctx, &builtIn); err != nil {
				return err
			}
			Expect(builtIn.Key()).To(Equal(ch.Key()))
			gorp.BeforeCommit(tx, func(context.Context) error { return rollback })
			return nil
		})).To(MatchError(rollback))
		Expect(chSvc.IsBuiltIn(ch.Key())).To(BeFalse())
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return chSvc.NewWriter(tx).Delete(ctx, ch.Key(), false)
		})).To(Succeed())
		next := newIndex()
		Expect(create(ctx, &next)).To(Succeed())
	})
})
