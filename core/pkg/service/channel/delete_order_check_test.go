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
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Delete order", func() {
	var (
		node  testutil.Node
		chSvc *channel.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		chSvc = openService(ctx, node)
	})

	createStored := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.Int64T,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return chSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	open := func(ctx context.Context, key channel.Key) (*framer.Writer, error) {
		return node.Framer.OpenWriter(ctx, framer.WriterConfig{
			ControlSubject: control.Subject{Key: "waiting", Name: "waiting"},
			Keys:           channel.Keys{key},
			Start:          telem.SecondTS,
			ArrivalTimed:   new(true),
		})
	}

	It("Should fail as not found a writer open that waits out the commit of a delete "+
		"of its stored channel", func(ctx SpecContext) {
		ch := createStored(ctx)
		opened := make(chan error, 1)
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			Expect(chSvc.NewWriter(tx).Delete(ctx, ch.Key(), false)).To(Succeed())
			// The hook of the delete claims the channel before this hook runs.
			gorp.BeforeCommit(tx, func(context.Context) error {
				go func() {
					w, err := open(context.WithoutCancel(ctx), ch.Key())
					if err == nil {
						err = w.Close()
					}
					opened <- err
				}()
				Consistently(opened).ShouldNot(Receive())
				return nil
			})
			return nil
		})).To(Succeed())
		var err error
		Eventually(opened).Should(Receive(&err))
		Expect(err).To(SatisfyAll(
			MatchError(cesium.ErrChannelNotFound),
			MatchError(ContainSubstring(fmt.Sprintf("%d", ch.Key()))),
		))
	})

	It(
		"Should fail the commit of a delete, and keep the stored channel, when a writer "+
			"opens on it after the Delete call",
		func(ctx SpecContext) {
			ch := createStored(ctx)
			type opened struct {
				w   *framer.Writer
				err error
			}
			var o opened
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				Expect(chSvc.NewWriter(tx).Delete(ctx, ch.Key(), false)).To(Succeed())
				opens := make(chan opened, 1)
				go func() {
					w, err := open(context.WithoutCancel(ctx), ch.Key())
					opens <- opened{w: w, err: err}
				}()
				Eventually(opens).Should(Receive(&o))
				Expect(o.err).ToNot(HaveOccurred())
				return nil
			})).To(SatisfyAll(
				MatchError(cesium.ErrOpen),
				MatchError(ContainSubstring(fmt.Sprintf(
					"channel <%d>: there are 1 unclosed writers/iterators accessing it",
					ch.Key(),
				))),
			))
			Expect(chSvc.NewRetrieve().
				Where(channel.MatchKeys(ch.Key())).
				Exists(ctx, node.DB)).To(BeTrue())
			written := telem.NewSeriesV[int64](1, 2)
			Expect(o.w.Write(frame.NewUnary(ch.Key(), written))).To(BeTrue())
			_, authorized := MustSucceed2(o.w.Commit())
			Expect(authorized).To(BeTrue())
			Expect(o.w.Close()).To(Succeed())
			key := cesium.ChannelKey(ch.Key())
			fr := MustSucceed(node.Storage.TS.Read(ctx, telem.TimeRangeMax, key))
			Expect(DataOf(fr.Get(key))).To(Equal(written.Data))
		},
	)
})
