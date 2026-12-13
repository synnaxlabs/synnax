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
		db        *testDB
		idx, data cesium.ChannelKey
	)
	setup := func(ctx SpecContext, opts ...cesium.Option) {
		GinkgoHelper()
		db = mustOpenDBOnFS(ctx, xfs.NewMem(), opts...)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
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
			Channels:       []cesium.ChannelKey{idx, data},
			Start:          10 * telem.SecondTS,
			Authorities:    []control.Authority{auth},
			Mode:           mode,
		}))
	}
	frame := func(stamp telem.TimeStamp, v int64) cesium.Frame {
		return telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{telem.NewSeriesV(stamp), telem.NewSeriesV(v)},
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
	stored := func(ctx SpecContext) ([]telem.TimeStamp, []int64) {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx, data))
		index, samples := fr.Get(idx), fr.Get(data)
		stamps := make([]telem.TimeStamp, 0, index.Len())
		for _, s := range index.Series {
			stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
		}
		values := make([]int64, 0, samples.Len())
		for _, s := range samples.Series {
			values = append(values, s.Unmarshal[int64]()...)
		}
		return stamps, values
	}

	It("Should restart the data of a stored writer past a gap that lost control left, "+
		"behind the end of a stream-only commit", func(ctx SpecContext) {
		setup(ctx)
		s := open(ctx, "stored", writer.ModePersistStream, 100)
		u := open(ctx, "stream", writer.ModeStreamOnly, 50)
		MustSucceed(s.Write(ctx, frame(10*telem.SecondTS, 1)))
		authority(u, 200, idx, data)
		late := 12*telem.SecondTS + 500*telem.MillisecondTS
		MustSucceed(u.Write(ctx, frame(late, 9)))
		Expect(u.Commit(ctx)).To(Equal(late + 1))
		authority(u, 50, idx)
		expectUnauthorized(s.Write(ctx, frame(11*telem.SecondTS, 2)))
		authority(u, 50, data)
		MustSucceed(s.Write(ctx, frame(12*telem.SecondTS, 3)))
		Expect(s.Commit(ctx)).To(Equal(12*telem.SecondTS + 1))
		Expect(u.Close()).To(Succeed())
		Expect(s.Close()).To(Succeed())
		stamps, values := stored(ctx)
		Expect(stamps).To(Equal([]telem.TimeStamp{
			10 * telem.SecondTS,
			11 * telem.SecondTS,
			12 * telem.SecondTS,
		}))
		Expect(values).To(Equal([]int64{1, 3}))
	})

	It("Should store each commit of a stored writer behind a stream-only commit "+
		"across a file switch", func(ctx SpecContext) {
		setup(ctx, cesium.WithFileSizeCap(10*telem.Byte))
		s := open(ctx, "stored", writer.ModePersistStream, 100)
		u := open(ctx, "stream", writer.ModeStreamOnly, 50)
		MustSucceed(s.Write(ctx, frame(10*telem.SecondTS, 1)))
		authority(u, 200, idx, data)
		MustSucceed(u.Write(ctx, frame(12*telem.SecondTS, 9)))
		Expect(u.Commit(ctx)).To(Equal(12*telem.SecondTS + 1))
		authority(u, 50, idx, data)
		MustSucceed(s.Write(ctx, frame(11*telem.SecondTS, 2)))
		MustSucceed(s.Commit(ctx))
		half := 11*telem.SecondTS + 500*telem.MillisecondTS
		MustSucceed(s.Write(ctx, frame(half, 3)))
		MustSucceed(s.Commit(ctx))
		Expect(u.Close()).To(Succeed())
		Expect(s.Close()).To(Succeed())
		stamps, values := stored(ctx)
		Expect(stamps).To(Equal([]telem.TimeStamp{
			10 * telem.SecondTS,
			11 * telem.SecondTS,
			half,
		}))
		Expect(values).To(Equal([]int64{1, 2, 3}))
	})
})
