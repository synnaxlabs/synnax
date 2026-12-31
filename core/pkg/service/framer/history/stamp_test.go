// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package history_test

import (
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/gorp"
	distframer "github.com/synnaxlabs/synnax/pkg/distribution/framer"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/history"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// The end of the published change to a calculation shows which stored sample the
// publisher found.
var _ = Describe("Samples after a change", func() {
	var (
		input, other channel.Key
		logs         *observer.ObservedLogs
		next         func() []distframer.HistoryChange
	)
	BeforeEach(func(ctx SpecContext) {
		var core zapcore.Core
		core, logs = observer.New(zapcore.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		sigs, pub, clock := openPublisher(ctx, history.Config{
			Instrumentation: alamos.New("history", alamos.WithLogger(logger)),
		})
		StartRun(sigs.Run)
		StartRun(pub.Run)
		next = openListStreamer(ctx, clock)
		input, other = createChannel(ctx), createChannel(ctx)
	})
	// calculate creates a calculation of input and other that primary times, and drains
	// its first change.
	calculate := func(ctx SpecContext, primary *channel.Key) channel.Key {
		GinkgoHelper()
		creator := calctestutil.Creator{
			DB: db, Channel: channelSvc, Calculation: calcSvc,
		}
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			Expression: "return " + nameOf(ctx, input) + " + " + nameOf(ctx, other),
			Primary:    primary,
		}))
		next()
		return calc.Key()
	}
	// rangeOf flushes, and returns the range of the published change to key.
	rangeOf := func(key channel.Key) telem.TimeRange {
		GinkgoHelper()
		changes := next()
		i := slices.IndexFunc(changes, func(c distframer.HistoryChange) bool {
			return c.Key == key
		})
		Expect(i).To(BeNumerically(">=", 0))
		return changes[i].TimeRange
	}
	from := func(start telem.TimeStamp) telem.TimeRange {
		return start.Range(telem.TimeStampMax)
	}

	It("Should find the next sample in a later domain", func(ctx SpecContext) {
		calc := calculate(ctx, &other)
		write(ctx, input, 20, 21)
		write(ctx, input, 10, 11)
		Expect(
			rangeOf(calc),
		).To(Equal((10 * telem.SecondTS).Range(20 * telem.SecondTS)))
		Expect(logs.All()).To(BeEmpty())
	})

	It("Should count samples across series and domains", func(ctx SpecContext) {
		calc := calculate(ctx, nil)
		w := openWriter(ctx, input, 100*telem.SecondTS, true)
		writeAndCommit(w, input, 100, 101, 102, 103, 104)
		writeAndCommit(w, input, 105, 106, 107, 108, 109)
		Expect(w.Close()).To(Succeed())
		write(ctx, input, 200, 201, 202, 203, 204, 205, 206, 207)
		write(ctx, input, 10, 11)
		Expect(rangeOf(calc)).To(Equal(
			(10 * telem.SecondTS).Add(-join.Stop).Range(206 * telem.SecondTS),
		))
	})

	It("Should find no end with too few samples", func(ctx SpecContext) {
		calc := calculate(ctx, nil)
		write(ctx, input, 100, 101, 102, 103, 104, 105, 106, 107)
		write(ctx, input, 200, 201, 202, 203, 204, 205, 206, 207)
		write(ctx, input, 10, 11)
		Expect(rangeOf(calc)).To(Equal(from((10 * telem.SecondTS).Add(-join.Stop))))
		Expect(logs.All()).To(BeEmpty())
	})

	It("Should find no end for a channel that stores nothing", func(ctx SpecContext) {
		calc := calculate(ctx, &other)
		changeHistory(ctx, input)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Delete(ctx, input, false)
		})).To(Succeed())
		Expect(rangeOf(calc)).To(Equal(from(10 * telem.SecondTS)))
		Expect(logs.All()).To(BeEmpty())
	})

	It("Should log a failed read and find no end", func(ctx SpecContext) {
		calc := calculate(ctx, &other)
		changeHistory(ctx, input)
		faulty.SetOptions(fstestutil.WithFailReadAt())
		defer faulty.SetOptions()
		Expect(rangeOf(calc)).To(Equal(from(10 * telem.SecondTS)))
		Expect(logs.All()).To(HaveLen(1))
		entry := logs.All()[0]
		Expect(entry.Level).To(Equal(zapcore.WarnLevel))
		fields := entry.ContextMap()
		Expect(fields).To(HaveKeyWithValue("channel", uint32(input)))
		Expect(fields).To(HaveKeyWithValue(
			"error", ContainSubstring(fstestutil.ErrFault.Error()),
		))
	})
})
