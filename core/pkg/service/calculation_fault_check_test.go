// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"sync"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Calculation fault checks", func() {
	It("Should hand a failed read of a pick to the error handler of the layer", func(
		ctx SpecContext,
	) {
		faulty := fstestutil.WrapFaultyFS(xfs.NewMem())
		store := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname: "data",
			Version: "0.0.0",
			KVFS:    vfs.NewMem(),
			TSFS:    faulty,
		}))
		StartRun(store.Run)
		n := testutil.NewNode(ctx, distribution.LayerConfig{Storage: store})
		var (
			mu      sync.Mutex
			handled []error
		)
		l := MustOpenContext(layer.Open(ctx, n, service.LayerConfig{
			ErrorHandler: func(err error) {
				mu.Lock()
				defer mu.Unlock()
				handled = append(handled, err)
			},
		}))
		createChannel := func(ch channel.Channel) channel.Channel {
			GinkgoHelper()
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		start := 10 * telem.SecondTS
		index := createChannel(channel.Channel{
			Name:     "input_time",
			DataType: telem.TimestampT,
			IsIndex:  true,
		})
		w := MustSucceed(n.Framer.OpenWriter(ctx, writer.Config{
			Keys:           channel.Keys{index.Key()},
			Start:          start,
			Sync:           new(true),
			ControlSubject: testSubject,
		}))
		Expect(w.Write(frame.NewUnary(
			index.Key(),
			telem.NewSeriesV(start, start.Add(telem.Second), start.Add(2*telem.Second)),
		))).To(BeTrue())
		_, authorized := MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		input := createChannel(channel.Channel{
			Name:       "input",
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		})
		out := createChannel(channel.Channel{
			Name:     "out",
			DataType: telem.Float32T,
			Virtual:  true,
		})
		c := calculation.Calculation{Output: out.Key(), Expression: "return input * 2"}
		createUnderFailedReads := func() error {
			faulty.SetOptions(fstestutil.WithFailReadAt())
			defer faulty.SetOptions()
			return n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Calculation.NewWriter(tx).Create(ctx, &c)
			})
		}
		Expect(createUnderFailedReads()).To(Succeed())
		Expect(c.Primary).To(Equal(new(input.Key())))
		mu.Lock()
		defer mu.Unlock()
		Expect(handled).To(ConsistOf(SatisfyAll(
			MatchError(fstestutil.ErrFault),
			MatchError(ContainSubstring("channel input ")),
		)))
	})
})
