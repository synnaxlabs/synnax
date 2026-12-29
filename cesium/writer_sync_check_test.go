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
	"fmt"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// errStopped is the error of each write at and after a crash point.
var errStopped = errors.New("stopped at the crash point")

// persistScenario commits two samples to each channel of keys, and returns the call
// that persists them and the writers that it opened.
type persistScenario func(
	ctx context.Context,
	db *cesium.DB,
	keys []cesium.ChannelKey,
) (func() error, []*cesium.Writer)

var _ = Describe("Check: a crash in the persist of a writer", func() {
	var (
		indexKey = cesium.ChannelKey(1)
		dataKeys = []cesium.ChannelKey{2, 3}
		keys     = append([]cesium.ChannelKey{indexKey}, dataKeys...)
		// sourceKey is a channel beside the index, whose stamps time a writer that
		// leaves out the index.
		sourceKey = cesium.ChannelKey(4)
		types     = testutil.Types(
			testutil.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: 2, Index: 1, DataType: telem.Int64T},
			testutil.Channel{Key: 3, Index: 1, DataType: telem.Int64T},
			testutil.Channel{Key: 4, Index: 1, DataType: telem.Int64T},
		)
		start = 10 * telem.SecondTS
	)
	// write writes and commits two samples to each channel of written. When written
	// leaves out the index, clock is the writer of the index, whose Sync makes the
	// stamps of the writer durable, as the Core sets it.
	write := func(
		ctx context.Context,
		db *cesium.DB,
		written []cesium.ChannelKey,
		clock *cesium.Writer,
	) *cesium.Writer {
		GinkgoHelper()
		cfg := cesium.WriterConfig{Start: start, Types: types}
		if clock != nil {
			cfg.Groups = []cesium.Group{{
				TimeOf:    sourceKey,
				Keys:      written,
				SyncClock: clock.Sync,
			}}
		} else {
			cfg.Clock, cfg.Channels = indexKey, written
		}
		w := MustSucceed(db.OpenWriter(ctx, cfg))
		series := make([]telem.Series, len(written))
		for i, k := range written {
			series[i] = telem.NewSeriesV[int64](1, 2)
			if k == indexKey {
				series[i] = telem.NewSeriesSecondsTSV(10, 11)
			}
		}
		if clock != nil {
			written = append([]cesium.ChannelKey{w.Clocks()[0]}, written...)
			series = append(
				[]telem.Series{telem.NewSeriesSecondsTSV(10, 11)},
				series...,
			)
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(written, series), nil))
		MustSucceed2(w.Commit(ctx, nil))
		return w
	}
	// counts reopens the DB of identity id on fs and returns the number of samples of
	// each key.
	counts := func(
		ctx SpecContext,
		fs xfs.FS,
		id uint64,
	) (map[cesium.ChannelKey]int64, error) {
		GinkgoHelper()
		db, err := cesium.Open(ctx, "", cesium.WithFS(fs), cesium.WithIdentity(id))
		if err != nil {
			return nil, err
		}
		out := make(map[cesium.ChannelKey]int64, len(keys))
		for _, k := range keys {
			fr, err := db.Read(ctx, telem.TimeRangeMax, k)
			if err != nil {
				return nil, errors.Combine(err, db.Close(ctx))
			}
			out[k] = fr.Get(k).Len()
		}
		if err := db.Close(ctx); err != nil {
			return nil, err
		}
		return out, nil
	}
	DescribeTable("Should show each sample of a writer whose persist returned, and "+
		"no data sample without its index sample, at each crash point",
		func(ctx SpecContext, scenario persistScenario) {
			var failures []string
			for at := int64(0); ; at++ {
				disk := MustSucceed(fault.New(fault.Config{}))
				// The write of number at, and each later one, fails, as a crash there
				// stops the process. The goroutines of Run write through the rule too.
				var (
					armed  atomic.Bool
					writes atomic.Int64
				)
				stopped := fstestutil.Intercept(disk)
				stopped.Add(
					fstestutil.On(
						fstestutil.OpWrite,
						fstestutil.OpWriteAt,
						fstestutil.OpTruncate,
						fstestutil.OpRemove,
					),
					func(_ *fstestutil.Call, next func() error) error {
						if armed.Load() && writes.Add(1) > at {
							return errStopped
						}
						return next()
					},
				)
				db := openDBOnFS(ctx, stopped)
				stop := GoRun(ctx, db.Run)
				persist, writers := scenario(ctx, db, keys)
				armed.Store(true)
				persisted := persist() == nil
				armed.Store(false)
				image := MustSucceed(disk.Crash(fault.CrashConfig{
					DataSurvivalRate:  1,
					EntrySurvivalRate: 1,
				}))
				found, err := counts(ctx, image, db.Identity().DB)
				switch {
				case err != nil:
					failures = append(failures, fmt.Sprintf(
						"crash point %d: reopen: %v", at, err,
					))
				default:
					for _, k := range dataKeys {
						if found[k] > found[indexKey] {
							failures = append(failures, fmt.Sprintf(
								"crash point %d: channel %d shows %d samples over "+
									"%d index samples",
								at, k, found[k], found[indexKey],
							))
						}
						if persisted && found[k] != 2 {
							failures = append(failures, fmt.Sprintf(
								"crash point %d: channel %d shows %d of 2 samples "+
									"after the persist returned",
								at, k, found[k],
							))
						}
					}
				}
				for _, w := range writers {
					Expect(w.Close(ctx)).To(Or(Succeed(), MatchError(errStopped)))
				}
				Expect(stop()).To(Or(Succeed(), MatchError(errStopped)))
				Expect(db.Close(ctx)).To(Or(Succeed(), MatchError(errStopped)))
				if persisted {
					break
				}
			}
			Expect(failures).To(BeEmpty())
		},
		Entry("in the Sync of a writer of the index and its data channels",
			func(
				ctx context.Context,
				db *cesium.DB,
				keys []cesium.ChannelKey,
			) (func() error, []*cesium.Writer) {
				w := write(ctx, db, keys, nil)
				return func() error { return w.Sync(ctx) }, []*cesium.Writer{w}
			},
		),
		Entry("in the Close of a writer of the index and its data channels",
			func(
				ctx context.Context,
				db *cesium.DB,
				keys []cesium.ChannelKey,
			) (func() error, []*cesium.Writer) {
				w := write(ctx, db, keys, nil)
				return func() error { return w.Close(ctx) }, []*cesium.Writer{w}
			},
		),
		Entry("in the Sync of a writer of data channels whose index another "+
			"writer committed",
			func(
				ctx context.Context,
				db *cesium.DB,
				keys []cesium.ChannelKey,
			) (func() error, []*cesium.Writer) {
				index := write(ctx, db, []cesium.ChannelKey{indexKey, sourceKey}, nil)
				data := write(ctx, db, keys[1:], index)
				return func() error { return data.Sync(ctx) }, []*cesium.Writer{
					data,
					index,
				}
			},
		),
		Entry("in the Close of a writer of data channels whose index another "+
			"writer committed",
			func(
				ctx context.Context,
				db *cesium.DB,
				keys []cesium.ChannelKey,
			) (func() error, []*cesium.Writer) {
				index := write(ctx, db, []cesium.ChannelKey{indexKey, sourceKey}, nil)
				data := write(ctx, db, keys[1:], index)
				return func() error { return data.Close(ctx) }, []*cesium.Writer{
					data,
					index,
				}
			},
		),
	)
})
