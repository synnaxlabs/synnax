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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Service", func() {
	var (
		db        *testDB
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
		live      = control.Subject{Key: "live", Name: "Live"}
		backfill  = control.Subject{Key: "backfill", Name: "Backfill"}
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, xfs.NewMem())
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
	})
	frame := func(seconds ...telem.TimeStamp) cesium.Frame {
		return telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(seconds...),
			telem.NewSeries(make([]int64, len(seconds))),
		})
	}
	open := func(
		ctx SpecContext,
		subject control.Subject,
		start telem.TimeStamp,
		mode cesium.WriterMode,
	) *storageWriter {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, storageConfig{
			ControlSubject: subject,
			Channels:       keys,
			Start:          start,
			Mode:           mode,
		}))
	}
	// refusal matches the refusal of a delete of tr that names holder.
	refusal := func(tr telem.TimeRange, holder string) OmegaMatcher {
		return SatisfyAll(
			MatchError(control.ErrUnauthorized),
			MatchError(ContainSubstring(fmt.Sprintf(
				"cannot access time range %v because %s holds it",
				tr,
				holder,
			))),
		)
	}
	// deleteRange deletes tr from idx and names the holder in a refusal.
	deleteRange := func(ctx SpecContext, tr telem.TimeRange) error {
		return db.svc.NameHolder(
			db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, tr),
			tr,
		)
	}

	Describe("Open", func() {
		It(
			"Should name the live writer that holds the start of a refused open",
			func(ctx SpecContext) {
				l := open(ctx, live, 10*telem.SecondTS, cesium.WriterModePersistStream)
				start := 15 * telem.SecondTS
				Expect(db.OpenWriter(ctx, storageConfig{
					ControlSubject: backfill,
					Channels:       keys,
					Start:          start,
					Mode:           cesium.WriterModePersistOnly,
				})).Error().To(refusal(
					start.Range(telem.TimeStampMax),
					"writer "+live.String(),
				))
				Expect(l.Close()).To(Succeed())
			},
		)
	})

	Describe("NameHolder", func() {
		It(
			"Should name the persist only writer that holds the time range, not a "+
				"live writer that opened before it",
			func(ctx SpecContext) {
				l := open(ctx, live, 10*telem.SecondTS, cesium.WriterModePersistStream)
				MustSucceed(l.Write(ctx, frame(100, 101)))
				b := open(
					ctx,
					backfill,
					20*telem.SecondTS,
					cesium.WriterModePersistOnly,
				)
				MustSucceed(b.Write(ctx, frame(20, 25, 30)))
				MustSucceed(b.Commit(ctx))
				tr := (20 * telem.SecondTS).Range(30 * telem.SecondTS)
				Expect(deleteRange(ctx, tr)).
					To(refusal(tr, "writer "+backfill.String()))
				Expect(b.Close()).To(Succeed())
				Expect(l.Close()).To(Succeed())
			},
		)

		It(
			"Should name a live writer whose domain starts before its open",
			func(ctx SpecContext) {
				l := open(ctx, live, 10*telem.SecondTS, cesium.WriterModePersistStream)
				MustSucceed(l.Write(ctx, frame(5, 6)))
				tr := (5 * telem.SecondTS).Range(6 * telem.SecondTS)
				Expect(deleteRange(ctx, tr)).To(refusal(tr, "writer "+live.String()))
				Expect(l.Close()).To(Succeed())
			},
		)
	})
})
