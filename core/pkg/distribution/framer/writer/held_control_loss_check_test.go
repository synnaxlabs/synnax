// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: Close of a writer on a source after a held commit and a loss "+
	"of control", func() {
	var (
		host      testutil.Node
		src, data channel.Key
	)
	BeforeEach(func(ctx SpecContext) {
		host = testutil.NewNode(ctx)
		keys := createData(ctx, host, "held_loss_source", "held_loss_data")
		src, data = keys[0], keys[1]
	})
	subject := func(name string) control.Subject {
		return control.Subject{Key: name, Name: name}
	}
	// open opens a session of key alone at 10 s, which auto commits when auto is true.
	// A session of data takes the times of src.
	open := func(
		ctx SpecContext,
		name string,
		key channel.Key,
		authority control.Authority,
		auto bool,
	) *writer.Writer {
		GinkgoHelper()
		cfg := writer.Config{
			ControlSubject:   subject(name),
			Keys:             channel.Keys{key},
			Start:            10 * telem.SecondTS,
			Authorities:      []control.Authority{authority},
			EnableAutoCommit: new(auto),
			Sync:             new(true),
		}
		if key == data {
			cfg.TimeOf = src
		}
		return MustSucceed(host.Framer.OpenWriter(ctx, cfg))
	}
	write := func(w *writer.Writer, values ...int64) bool {
		GinkgoHelper()
		seconds := make([]telem.TimeStamp, len(values))
		for i, v := range values {
			seconds[i] = telem.TimeStamp(9 + v)
		}
		return MustSucceed(w.Write(timedFrame(
			w, seconds, channel.Keys{data}, telem.NewSeriesV(values...),
		)))
	}

	DescribeTable(
		"Should store the samples that a commit of the writer held, and no other, "+
			"when another writer takes the channel",
		func(ctx SpecContext, auto, beforeLoss bool, want [][]int64) {
			c := open(ctx, "source", src, 100, false)
			DeferCleanup(func() { Expect(c.Close()).To(Succeed()) })
			a := open(ctx, "a", data, 200, auto)
			b := open(ctx, "b", data, 100, false)
			DeferCleanup(func() { Expect(b.Close()).To(Succeed()) })
			Expect(
				c.Write(clockedFrame(c, channel.Keys{src}, 10, 11, 12, 13)),
			).To(BeTrue())
			end, authorized := MustSucceed2(c.Commit())
			Expect(end).To(Equal(13*telem.SecondTS + 1))
			Expect(authorized).To(BeTrue())
			Expect(write(a, 1, 2, 3)).To(BeTrue())
			end, authorized = MustSucceed2(a.Commit())
			Expect(end).To(Equal(12*telem.SecondTS + 1))
			Expect(authorized).To(BeTrue())
			if beforeLoss {
				Expect(write(a, 4)).To(BeTrue())
			}
			By("Taking control of the data channel from the writer")
			Expect(b.SetAuthority(writer.Config{
				Keys:           channel.Keys{data},
				Authorities:    []control.Authority{250},
				ControlSubject: subject("b"),
			})).To(Succeed())
			if !beforeLoss {
				Expect(write(a, 4)).To(BeFalse())
			}
			Expect(a.Close()).To(Succeed())
			for i, w := range want {
				Expect(
					readSecond(ctx, host, data, 10+i),
				).To(Equal(w), "second %d", 10+i)
			}
		},
		Entry(
			"when it wrote 4 before the loss and did not commit it",
			false, true,
			[][]int64{{1}, {2}, {3}, {}},
		),
		Entry(
			"when it auto commits and wrote 4 before the loss",
			true, true,
			[][]int64{{1}, {2}, {3}, {4}},
		),
		Entry(
			"when it wrote 4 after the loss, which refuses the write",
			false, false,
			[][]int64{{1}, {2}, {3}, {}},
		),
	)
})
