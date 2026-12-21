// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"context"
	"strconv"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// step is one call of a writer of the data, a writer of its index, or the DB.
type step int

const (
	dataWrite step = iota
	dataCommit
	dataClose
	indexOpen
	indexWrite
	indexCommit
	indexClose
)

const aheadSamples = 40

var _ = Describe("Samples written before their stamps", func() {
	var (
		fs      xfs.FS
		db      *cesium.DB
		mu      sync.Mutex
		reports []error
		index   cesium.ChannelKey
		data    cesium.ChannelKey
		text    cesium.ChannelKey
		types   map[cesium.ChannelKey]telem.DataType
	)
	BeforeEach(func(ctx SpecContext) {
		fs, reports = xfs.NewMem(), nil
		db = mustOpenDBOnFS(
			ctx,
			fs,
			cesium.WithPointerLog(),
			cesium.WithErrorHandler(func(err error) {
				mu.Lock()
				defer mu.Unlock()
				reports = append(reports, err)
			}),
		)
		index, data, text = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		types = testutil.Types(
			testutil.Channel{Key: index, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: index, DataType: telem.Float64T},
			testutil.Channel{Key: text, Index: index, DataType: telem.StringT},
		)
	})

	DescribeTable(
		"Should store each sample that a writer of the data accepted once its "+
			"stamps are stored, or count it in the error of the Close",
		func(ctx SpecContext, dropped int, steps ...step) {
			values := make([]float64, aheadSamples)
			texts := make([]string, aheadSamples)
			stamps := make([]telem.TimeStamp, aheadSamples)
			for i := range aheadSamples {
				values[i] = float64(i)
				texts[i] = strconv.Itoa(i) + strings.Repeat("x", i%5)
				stamps[i] = telem.TimeStamp(10+i) * telem.SecondTS
			}
			var iw *cesium.Writer
			dw := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Groups: []cesium.Group{{
					Index: index,
					Keys:  []cesium.ChannelKey{data, text},
					SyncClock: func(ctx context.Context) error {
						if iw == nil {
							return nil
						}
						return iw.Sync(ctx)
					},
				}},
				Types: types,
				Start: stamps[0],
			}))
			var closeErr error
			for _, s := range steps {
				switch s {
				case dataWrite:
					MustSucceed2(dw.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{data, text},
						[]telem.Series{
							telem.NewSeriesV(values...),
							telem.NewSeriesV(texts...),
						},
					), nil))
				case dataCommit:
					MustSucceed2(dw.Commit(ctx, nil))
				case dataClose:
					closeErr = dw.Close(ctx)
				case indexOpen:
					iw = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Start:    stamps[0],
						Channels: []cesium.ChannelKey{index},
						Types:    types,
						Clock:    index,
					}))
				case indexWrite:
					MustSucceed2(iw.Write(ctx, telem.UnaryFrame(
						index,
						telem.NewSeriesV(stamps...),
					), nil))
				case indexCommit:
					MustSucceed2(iw.Commit(ctx, nil))
				case indexClose:
					Expect(iw.Close(ctx)).To(Succeed())
				default:
					Fail("unknown step")
				}
			}
			if dropped == 0 {
				Expect(closeErr).ToNot(HaveOccurred())
			} else {
				Expect(closeErr).To(SatisfyAll(
					MatchError(cesium.ErrSamplesDropped),
					MatchError(ContainSubstring("count %d", dropped)),
				))
			}
			for _, key := range []cesium.ChannelKey{data, text} {
				got := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)
				Expect(got.Len()).To(BeEquivalentTo(aheadSamples - dropped))
			}
			// Each stored value reads at its own stamp, not only in its order.
			for i := range aheadSamples - dropped {
				at := stamps[i].Range(stamps[i] + 1)
				fr := MustSucceed(db.Read(ctx, at, data, text))
				Expect(fr.Get(data).Series).To(ConsistOf(MatchSeriesDataV(values[i])))
				Expect(fr.Get(text).Series).To(ConsistOf(MatchSeriesDataV(texts[i])))
			}
			mu.Lock()
			defer mu.Unlock()
			Expect(reports).To(BeEmpty())
		},
		Entry(
			"the index writes and commits first",
			0,
			indexOpen, indexWrite, indexCommit, dataWrite, dataCommit,
			dataClose, indexClose,
		),
		Entry(
			"the data commits, then the index stamps, and the data closes last",
			0,
			indexOpen, dataWrite, dataCommit,
			indexWrite, indexCommit, indexClose, dataClose,
		),
		Entry(
			"the index writes, the data commits, then the index commits",
			0,
			indexOpen, dataWrite, indexWrite, dataCommit, indexCommit,
			dataClose, indexClose,
		),
		Entry(
			"the data writes and commits before the index opens",
			0,
			dataWrite, dataCommit, indexOpen, indexWrite, indexCommit,
			dataClose, indexClose,
		),
		Entry(
			"the data commits before the index opens, and the index closes first",
			0,
			dataWrite,
			dataCommit,
			indexOpen,
			indexWrite,
			indexCommit,
			indexClose,
			dataClose,
		),
		Entry(
			"the data closes before the index stamps",
			aheadSamples,
			indexOpen, dataWrite, dataCommit, dataClose,
			indexWrite, indexCommit, indexClose,
		),
		Entry(
			"the data closes before the index opens",
			aheadSamples,
			dataWrite, dataCommit, dataClose,
			indexOpen, indexWrite, indexCommit, indexClose,
		),
		Entry(
			"no writer of the index opens",
			aheadSamples,
			dataWrite, dataCommit, dataClose,
		),
	)
})

var _ = Describe("Early samples at the entry limit", func() {
	It("Should refuse a write past the limit, and store the samples that it "+
		"kept once their stamps are stored", func(ctx SpecContext) {
		db := mustOpenDBOnFS(
			ctx,
			xfs.NewMem(),
			cesium.WithPointerLog(),
			cesium.WithLogDeleteReserve(log.MinDeleteReserve),
		)
		index, data := GenerateChannelKey(), GenerateChannelKey()
		types := testutil.Types(withIndex(index, data, telem.Float64T)...)
		const frameSamples = 4096
		dw := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Index: index, Keys: []cesium.ChannelKey{data}}},
			Types:  types,
			Start:  telem.SecondTS,
		}))
		var values []float64
		write := func() error {
			GinkgoHelper()
			next := make([]float64, frameSamples)
			for i := range next {
				next[i] = float64(len(values) + i)
			}
			_, _, err := dw.Write(
				ctx,
				telem.UnaryFrame(data, telem.NewSeriesV(next...)),
				nil,
			)
			if err == nil {
				values = append(values, next...)
			}
			return err
		}
		var err error
		for range 64 {
			if err = write(); err != nil {
				break
			}
		}
		Expect(err).To(SatisfyAll(
			MatchError(cesium.ErrSamplesDropped),
			MatchError(ContainSubstring("count %d", frameSamples)),
		))
		Expect(values).ToNot(BeEmpty())
		MustSucceed2(dw.Commit(ctx, nil))
		stamps := make([]telem.TimeStamp, len(values))
		for i := range stamps {
			stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
		}
		iw := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Start:    telem.SecondTS,
			Channels: []cesium.ChannelKey{index},
			Types:    types,
			Clock:    index,
		}))
		MustSucceed2(iw.Write(
			ctx,
			telem.UnaryFrame(index, telem.NewSeriesV(stamps...)),
			nil,
		))
		MustSucceed2(iw.Commit(ctx, nil))
		Expect(iw.Close(ctx)).To(Succeed())
		Expect(dw.Close(ctx)).To(Succeed())
		got := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data)
		stored := telem.Series{DataType: telem.Float64T}
		for _, s := range got.Series {
			// Value v has stamp v+1 seconds, and the stamps of a series touch.
			v := s.Unmarshal[float64]()
			Expect(s.TimeRange).To(Equal(stamps[int(v[0])].Range(
				stamps[int(v[len(v)-1])] + 1,
			)))
			stored.Data = append(stored.Data, s.Data...)
		}
		Expect(stored).To(MatchSeriesDataV(values...))
	})
})
