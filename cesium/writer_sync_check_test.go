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
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// errStopped is the error of each write at and after a crash point.
var errStopped = errors.New("stopped at the crash point")

// stopCount fails the write of number at, counted from 0 while armed, and every later
// write, as a crash there stops the process. The goroutines of Run write through it
// too.
type stopCount struct {
	armed atomic.Bool
	n     atomic.Int64
	at    int64
}

func (c *stopCount) step() error {
	if !c.armed.Load() {
		return nil
	}
	if c.n.Add(1) > c.at {
		return errStopped
	}
	return nil
}

// stopFS fails the writes that its count stops.
type stopFS struct {
	xfs.FS
	count *stopCount
}

func (f stopFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return stopFS{FS: sub, count: f.count}, nil
}

func (f stopFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return stopFile{File: file, count: f.count}, nil
}

func (f stopFS) Remove(name string) error {
	if err := f.count.step(); err != nil {
		return err
	}
	return f.FS.Remove(name)
}

type stopFile struct {
	xfs.File
	count *stopCount
}

func (f stopFile) Write(p []byte) (int, error) {
	if err := f.count.step(); err != nil {
		return 0, err
	}
	return f.File.Write(p)
}

func (f stopFile) WriteAt(p []byte, off int64) (int, error) {
	if err := f.count.step(); err != nil {
		return 0, err
	}
	return f.File.WriteAt(p, off)
}

func (f stopFile) Truncate(size int64) error {
	if err := f.count.step(); err != nil {
		return err
	}
	return f.File.Truncate(size)
}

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
			for at := 0; ; at++ {
				disk := MustSucceed(fault.New(fault.Config{}))
				count := &stopCount{at: int64(at)}
				db := openDBOnFS(ctx, stopFS{FS: disk, count: count})
				stop := GoRun(ctx, db.Run)
				persist, writers := scenario(ctx, db, keys)
				count.armed.Store(true)
				persisted := persist() == nil
				count.armed.Store(false)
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
