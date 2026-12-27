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
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Stored writer behind a stream-only commit on the old layout", func() {
	var (
		db     *testDB
		on, by cesium.ChannelKey
	)
	setup := func(ctx SpecContext, opts ...cesium.Option) {
		GinkgoHelper()
		db = mustOpenDBOnFS(ctx, xfs.NewMem(), opts...)
		on, by = db.createStored(ctx, telem.Int64T), db.createStored(ctx, telem.Int64T)
	}
	open := func(
		ctx SpecContext,
		name string,
		mode writer.Mode,
		auth control.Authority,
	) *storageWriter {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, storageConfig{
			ControlSubject: control.Subject{Key: name, Name: name},
			Channels:       []cesium.ChannelKey{on, by},
			Start:          10 * telem.SecondTS,
			Authorities:    []control.Authority{auth},
			Mode:           mode,
		}))
	}
	// frame returns a frame for w that holds v on both channels at stamp.
	frame := func(w *storageWriter, stamp telem.TimeStamp, v int64) cesium.Frame {
		GinkgoHelper()
		return telem.MultiFrame(
			[]cesium.ChannelKey{w.clock(on), on, by},
			[]telem.Series{
				telem.NewSeriesV(stamp), telem.NewSeriesV(v), telem.NewSeriesV(v),
			},
		)
	}
	authority := func(
		w *storageWriter,
		auth control.Authority,
		keys ...cesium.ChannelKey,
	) {
		GinkgoHelper()
		Expect(w.SetAuthority(storageConfig{
			Channels:    keys,
			Authorities: []control.Authority{auth},
		})).To(Succeed())
	}
	// stored returns the times and the samples of key.
	stored := func(
		ctx SpecContext,
		key cesium.ChannelKey,
	) ([]telem.TimeStamp, []int64) {
		GinkgoHelper()
		return db.stamps(ctx, key), db.values(ctx, telem.TimeRangeMax, key)
	}

	It(
		"Should restart a channel of a stored writer past a gap that lost control left, "+
			"behind the end of a stream-only commit",
		func(ctx SpecContext) {
			setup(ctx)
			s := open(ctx, "stored", writer.ModePersistStream, 100)
			u := open(ctx, "stream", writer.ModeStreamOnly, 50)
			MustSucceed(s.Write(ctx, frame(s, 10*telem.SecondTS, 1)))
			authority(u, 200, on, by)
			late := 12*telem.SecondTS + 500*telem.MillisecondTS
			MustSucceed(u.Write(ctx, frame(u, late, 9)))
			Expect(u.Commit(ctx)).To(Equal(late + 1))
			authority(u, 50, on)
			expectUnauthorized(s.Write(ctx, frame(s, 11*telem.SecondTS, 2)))
			authority(u, 50, by)
			MustSucceed(s.Write(ctx, frame(s, 12*telem.SecondTS, 3)))
			Expect(s.Commit(ctx)).To(Equal(12*telem.SecondTS + 1))
			Expect(u.Close()).To(Succeed())
			Expect(s.Close()).To(Succeed())
			stamps, values := stored(ctx, on)
			Expect(stamps).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS,
				11 * telem.SecondTS,
				12 * telem.SecondTS,
			}))
			Expect(values).To(Equal([]int64{1, 2, 3}))
			stamps, values = stored(ctx, by)
			Expect(stamps).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS,
				12 * telem.SecondTS,
			}))
			Expect(values).To(Equal([]int64{1, 3}))
		},
	)

	It("Should store each commit of a stored writer behind a stream-only commit "+
		"across a file switch", func(ctx SpecContext) {
		setup(ctx, cesium.WithFileSizeCap(10*telem.Byte))
		s := open(ctx, "stored", writer.ModePersistStream, 100)
		u := open(ctx, "stream", writer.ModeStreamOnly, 50)
		MustSucceed(s.Write(ctx, frame(s, 10*telem.SecondTS, 1)))
		authority(u, 200, on, by)
		MustSucceed(u.Write(ctx, frame(u, 12*telem.SecondTS, 9)))
		Expect(u.Commit(ctx)).To(Equal(12*telem.SecondTS + 1))
		authority(u, 50, on, by)
		MustSucceed(s.Write(ctx, frame(s, 11*telem.SecondTS, 2)))
		MustSucceed(s.Commit(ctx))
		half := 11*telem.SecondTS + 500*telem.MillisecondTS
		MustSucceed(s.Write(ctx, frame(s, half, 3)))
		MustSucceed(s.Commit(ctx))
		Expect(u.Close()).To(Succeed())
		Expect(s.Close()).To(Succeed())
		for _, key := range []cesium.ChannelKey{on, by} {
			stamps, values := stored(ctx, key)
			Expect(stamps).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS,
				11 * telem.SecondTS,
				half,
			}))
			Expect(values).To(Equal([]int64{1, 2, 3}))
		}
	})
})
