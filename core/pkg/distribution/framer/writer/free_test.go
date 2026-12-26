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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("The alignments of a virtual channel across a restart", func() {
	var (
		key   = channel.NewKey(1, 1)
		start = time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC)
	)
	// written opens a service whose clock reads now, as a Core that starts at now does,
	// and returns the domains of one write by each of three writers in turn.
	written := func(ctx SpecContext, now time.Time) []uint32 {
		GinkgoHelper()
		db := MustOpenContext(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs.NewMem()),
			cesium.WithLogFileSize(logFileSize),
		))
		DeferCleanup(StartRun(db.Run))
		writes := confluence.NewStream[relay.Response](10)
		svc := MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:           db,
			Writes:       writes,
			RelayStopped: make(chan struct{}),
			Clock:        timetestutil.NewClock(now),
		}))
		tdb := &testDB{DB: db}
		Expect(tdb.CreateChannel(ctx, virtualChannel(cesium.ChannelKey(key)))).
			To(Succeed())
		svc.SetChannelResolver(tdb)
		domains := make([]uint32, 3)
		for i := range domains {
			w := MustSucceed(svc.Open(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           channel.Keys{key},
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
			}))
			Expect(w.Write(frame.NewUnary(key, telem.NewSeriesV[int64](1)))).
				To(BeTrue())
			var res relay.Response
			Eventually(ctx, writes.Outlet()).Should(Receive(&res))
			domains[i] = SeriesAt(res.Frame, 0).Alignment.DomainIndex()
			Expect(w.Close()).To(Succeed())
		}
		return domains
	}

	It("Should give no domain again after a restart", func(ctx SpecContext) {
		before := written(ctx, start)
		Expect(before).To(Equal([]uint32{before[0], before[0] + 1, before[0] + 2}))
		Expect(before[0]).To(BeNumerically(">", telem.LeadingDomain))
		Expect(written(ctx, start.Add(3*time.Second))[0]).
			To(BeNumerically(">", before[2]))
	})

	It("Should start at the first leading domain when the clock is before 2026", func(
		ctx SpecContext,
	) {
		Expect(written(ctx, time.Unix(0, 0))).To(Equal([]uint32{
			telem.LeadingDomain + 1, telem.LeadingDomain + 2, telem.LeadingDomain + 3,
		}))
	})
})
