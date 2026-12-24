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
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the time of a value in front of old data", func() {
	noStored := MatchError(ContainSubstring("has no stored sample at"))
	DescribeTable("Should not take the time of old data after a handover",
		func(ctx SpecContext, old, commits bool) {
			db := openTestDB(ctx, fs.NewMem())
			data := db.createStored(ctx, telem.Int64T)
			derived := db.createStored(ctx, telem.Int64T)
			open := func(
				name string,
				auth control.Authority,
				start int64,
				commits bool,
			) *writer.Writer {
				GinkgoHelper()
				cfg := controlConfig(name, auth, channel.Key(data))
				cfg.Start = telem.TimeStamp(start) * telem.SecondTS
				cfg.EnableAutoCommit = new(commits)
				return MustSucceed(db.svc.Open(ctx, cfg))
			}
			write := func(w *writer.Writer, second int64) {
				GinkgoHelper()
				Expect(w.Write(timedFrame(
					w,
					[]telem.TimeStamp{telem.TimeStamp(second)},
					channel.Keys{channel.Key(data)},
					telem.NewSeriesV(second),
				))).To(BeTrue())
			}
			if old {
				w := open("old", 200, 1000, true)
				write(w, 1000)
				Expect(w.Close()).To(Succeed())
			}
			source := open("source", 200, 10, true)
			write(source, 10)
			write(source, 11)
			cfg := controlConfig("timed", 200, channel.Key(derived))
			cfg.TimeOf, cfg.EnableAutoCommit = channel.Key(data), new(true)
			timed := MustSucceed(db.svc.Open(ctx, cfg))
			value := func(second int64) {
				GinkgoHelper()
				Expect(timed.Write(timedFrame(
					timed,
					[]telem.TimeStamp{telem.TimeStamp(second)},
					channel.Keys{channel.Key(derived)},
					telem.NewSeriesV(second),
				))).To(BeTrue())
			}
			value(10)
			value(11)
			live := open("live", 250, 12, false)
			write(live, 12)
			stamps := []telem.TimeStamp{10 * telem.SecondTS, 11 * telem.SecondTS}
			if commits {
				MustSucceed2(live.Commit())
				value(12)
				stamps = append(stamps, 12*telem.SecondTS)
				Expect(timed.Close()).To(Succeed())
			} else {
				Expect(timed.Write(timedFrame(
					timed,
					[]telem.TimeStamp{12},
					channel.Keys{channel.Key(derived)},
					telem.NewSeriesV[int64](12),
				))).Error().To(noStored)
				Expect(timed.Close()).To(noStored)
			}
			Expect(live.Close()).To(Succeed())
			Expect(source.Close()).To(Succeed())
			Expect(db.stamps(ctx, derived)).To(Equal(stamps))
		},
		Entry("in front of old data, before the sample commits", true, false),
		Entry("in front of old data, once the sample commits", true, true),
		Entry("with no old data, before the sample commits", false, false),
		Entry("with no old data, once the sample commits", false, true),
	)
})
