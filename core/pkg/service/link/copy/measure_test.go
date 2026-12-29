// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package copy_test

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	linkcopy "github.com/synnaxlabs/synnax/pkg/service/link/copy"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// These specs measure, and never merge.
var _ = Describe("Measure", func() {
	report := func(format string, args ...any) {
		AddReportEntry(
			fmt.Sprintf("MEASURED "+format, args...),
			ReportEntryVisibilityAlways,
		)
	}
	names := func(n int) []string {
		all := make([]string, n)
		for i := range all {
			all[i] = fmt.Sprintf("c_%05d", i)
		}
		return all
	}
	size := func(stat linkcopy.ProgressStatus) string {
		GinkgoHelper()
		return fmt.Sprintf(
			"%d positions, %d late spans, %d bytes as JSON, %d as msgpack",
			len(stat.Details.Positions), len(stat.Details.Fills),
			len(MustSucceed(json.Codec.Encode(stat))),
			len(MustSucceed(msgpack.Codec.Encode(stat))),
		)
	}

	It("Should measure a line with a third of the needed speed", func(ctx SpecContext) {
		const (
			perWrite = 9
			interval = 100 * time.Millisecond
			length   = 10 * time.Minute
		)
		here := serveSender(ctx, "Core A")
		here.saveInterval = 10 * telem.Second
		here.reopen(ctx)
		other, setRate := testutil.ServeOnLine(ctx, "Core B")
		line := here.LinkTo(ctx, other, "Core B")
		keys := here.channels(ctx, nil, names(1000)...)
		w := MustSucceed(here.Framer.OpenWriter(
			context.WithoutCancel(ctx),
			framer.WriterConfig{
				Keys:           keys,
				TimeGroups:     []channel.Keys{keys},
				ControlSubject: control.Subject{Name: "Recorder"},
			},
		))
		clock := w.Clocks()[keys[0]]
		stop := here.start(ctx, here.newTask(ctx, "Copy", linkcopy.Config{
			Link: line, Sources: []linkcopy.Source{{Every: 1}},
		}))
		// The samples need three times this.
		setRate(250_000)
		start := time.Now()
		last := telem.Now()
		written := 0
		show := func() {
			GinkgoHelper()
			stat := MustSucceed(here.progressTo(ctx, other))
			held := MustSucceed(here.copyOf(ctx, other, keys[0]))
			ranges := other.Held(ctx, held.Key())
			report("after %s: %d samples of each channel written here, %d time ranges "+
				"with data there, %s", time.Since(start).Truncate(time.Second), written,
				len(ranges), size(stat))
		}
		marks := []time.Duration{2 * time.Minute, 5 * time.Minute, length}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for time.Since(start) < length+20*time.Second {
			Eventually(ticker.C).Should(Receive())
			now := telem.Now()
			times := make([]telem.TimeStamp, perWrite)
			values := make([]int64, perWrite)
			for i := range times {
				times[i] = last + (now-last)*telem.TimeStamp(i+1)/perWrite
				values[i] = int64(written + i)
			}
			last = now
			written += perWrite
			fr := framer.Frame{}.Append(clock, telem.NewSeriesV(times...))
			for _, key := range keys {
				fr = fr.Append(key, telem.NewSeries(values))
			}
			MustSucceed(w.Write(fr))
			if len(marks) > 0 && time.Since(start) > marks[0] {
				marks = marks[1:]
				show()
			}
		}
		Expect(w.Close()).To(Succeed())
		setRate(0)
		fast := time.Now()
		held := MustSucceed(here.copyOf(ctx, other, keys[0])).Key()
		Eventually(func() int { return len(other.Stored(ctx, held)) }).
			WithTimeout(5 * time.Minute).WithPolling(time.Second).
			Should(Equal(written))
		report("filled %s after the line was fast again", time.Since(fast))
		begin := time.Now()
		other.Stored(ctx, held)
		there := time.Since(begin)
		begin = time.Now()
		here.Stored(ctx, keys[0])
		report(
			"read of one channel, %d samples: %s there, %s here, %d time ranges there",
			written,
			there,
			time.Since(begin),
			len(other.Held(ctx, held)),
		)
		stop()
		report("after the stop: %s", size(MustSucceed(here.progressTo(ctx, other))))
	}, SpecTimeout(25*time.Minute))

	DescribeTable(
		"Should measure a start with nothing new",
		func(ctx SpecContext, n int) {
			here, other := serveSender(ctx, "Core A"), testutil.Serve(ctx, "Core B")
			line := here.LinkTo(ctx, other, "Core B")
			keys := here.channels(ctx, nil, names(n)...)
			here.store(ctx, keys, 1, 2, 3)
			t := here.newTask(ctx, "Copy", linkcopy.Config{
				Link: line, Sources: []linkcopy.Source{{Every: 1}},
			})
			begin := time.Now()
			stop := here.start(ctx, t)
			last := keys[len(keys)-1]
			Eventually(func(g Gomega) {
				held := MustSucceed(here.copyOf(ctx, other, last))
				g.Expect(other.Stored(ctx, held.Key())).To(HaveLen(3))
			}).WithTimeout(5 * time.Minute).Should(Succeed())
			report("%d channels: %s to the last sample of the first start", n,
				time.Since(begin))
			stop()
			begin = time.Now()
			stop = here.start(ctx, t)
			report("%d channels: %s for a start with nothing new", n, time.Since(begin))
			stop()
			begin = time.Now()
			for _, key := range keys {
				MustSucceed(here.Channel.TimesWithData(ctx, key, telem.TimeRange{
					Start: 4 * telem.SecondTS, End: telem.TimeStampMax,
				}))
			}
			report("%d channels: %s for one scan", n, time.Since(begin))
		},
		SpecTimeout(10*time.Minute),
		Entry("of 1,000 channels", 1000),
		Entry("of 10,000 channels", 10_000),
	)
})
