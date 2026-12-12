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
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xerrors "github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("History handlers that call the DB", func() {
	var (
		db         *cesium.DB
		key, other cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, xfs.NewMem())
		key, other = GenerateChannelKey(), GenerateChannelKey()
		for _, k := range []cesium.ChannelKey{key, other} {
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key: k, IsIndex: true, DataType: telem.TimestampT,
			})).To(Succeed())
			Expect(writeSeries(
				ctx, db,
				k,
				10*telem.SecondTS,
				telem.NewSeriesSecondsTSV(10, 11),
			)).To(Succeed())
			Expect(writeSeries(
				ctx, db,
				k,
				0,
				telem.NewSeriesSecondsTSV(0, 1),
			)).To(Succeed())
		}
	})
	written := (10 * telem.SecondTS).Range(11 * telem.SecondTS)
	earliest := telem.TimeStamp(0).Range(2 * telem.SecondTS)
	calls := map[string]func(context.Context, cesium.HistoryChange) error{
		"a read of the changed range": func(
			ctx context.Context,
			c cesium.HistoryChange,
		) error {
			_, err := db.Read(ctx, c.TimeRange, c.Key)
			return err
		},
		"a create of a channel on the changed index": func(
			ctx context.Context,
			c cesium.HistoryChange,
		) error {
			return db.CreateChannel(ctx, cesium.Channel{
				Key:      GenerateChannelKey(),
				Index:    c.Key,
				DataType: telem.Float32T,
			})
		},
		"a delete of the changed channel's data before the change": func(
			ctx context.Context,
			c cesium.HistoryChange,
		) error {
			return db.DeleteTimeRange(ctx, []cesium.ChannelKey{c.Key}, earliest)
		},
		"a delete of another channel": func(
			ctx context.Context,
			_ cesium.HistoryChange,
		) error {
			return db.DeleteTimeRange(ctx, []cesium.ChannelKey{other}, written)
		},
	}
	changes := map[string]func(context.Context) error{
		"a backfill write": func(ctx context.Context) error {
			return writeSeries(
				ctx, db,
				key,
				2*telem.SecondTS,
				telem.NewSeriesSecondsTSV(2, 3),
			)
		},
		"a backfill commit that persists the index": func(ctx context.Context) error {
			w, err := db.OpenWriter(ctx, cesium.WriterConfig{
				Start:    2 * telem.SecondTS,
				Channels: []cesium.ChannelKey{key},
				Clock:    key,
			})
			if err != nil {
				return err
			}
			if _, _, err = w.Write(ctx, telem.UnaryFrame(
				key,
				telem.NewSeriesSecondsTSV(2, 3),
			), nil); err == nil {
				_, _, err = w.Commit(ctx, nil)
			}
			return xerrors.Join(err, w.Close())
		},
		"a delete": func(ctx context.Context) error {
			return db.DeleteTimeRange(ctx, []cesium.ChannelKey{key}, written)
		},
	}
	for changeName, change := range changes {
		for callName, call := range calls {
			It("Should finish "+changeName+" whose handler makes "+callName, func(
				ctx SpecContext,
			) {
				called := make(chan error, 1)
				DeferCleanup(db.OnHistoryChange(
					func(ctx context.Context, c cesium.HistoryChange) {
						if c.Key != key {
							return
						}
						select {
						case called <- call(ctx, c):
						default:
						}
					},
				))
				done := make(chan error, 1)
				go func() { done <- change(ctx) }()
				Eventually(done, 5*time.Second).Should(Receive(Succeed()))
				Eventually(called).Should(Receive(Succeed()))
			})
		}
	}

	Describe("A handler that commits another writer of the index", func() {
		var clock, data, held cesium.ChannelKey
		BeforeEach(func(ctx SpecContext) {
			clock = GenerateChannelKey()
			data = GenerateChannelKey()
			held = GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: clock, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: clock, DataType: telem.Int64T},
				cesium.Channel{Key: held, Index: clock, DataType: telem.Int64T},
			)).To(Succeed())
			// Later samples make a commit of clock or data a history change. The held
			// channel has none, so its own commit changes no history.
			laterKeys := []cesium.ChannelKey{clock, data}
			later := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Start: 10 * telem.SecondTS, Channels: laterKeys, Clock: clock,
			}))
			MustSucceed2(later.Write(ctx, telem.MultiFrame(laterKeys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11),
				telem.NewSeriesV[int64](1, 2),
			}), nil))
			MustSucceed2(later.Commit(ctx, nil))
			Expect(later.Close()).To(Succeed())
		})
		// open opens a writer of keys at the start of the commits before the later
		// samples.
		open := func(
			ctx context.Context,
			keys []cesium.ChannelKey,
		) (*cesium.Writer, error) {
			return db.OpenWriter(ctx, cesium.WriterConfig{
				Start: 2 * telem.SecondTS, Channels: keys, Clock: clock,
			})
		}
		DescribeTable("Should finish", func(
			ctx SpecContext,
			change func(context.Context) error,
		) {
			var fired atomic.Bool
			called := make(chan error, 1)
			DeferCleanup(
				db.OnHistoryChange(func(ctx context.Context, _ cesium.HistoryChange) {
					// The commit of the handler reports a change of its own.
					if !fired.CompareAndSwap(false, true) {
						return
					}
					called <- func() error {
						other, err := open(ctx, []cesium.ChannelKey{clock})
						if err != nil {
							return err
						}
						if _, _, err = other.Write(ctx, telem.UnaryFrame(
							clock,
							telem.NewSeriesSecondsTSV(6, 7),
						), nil); err == nil {
							_, _, err = other.Commit(ctx, nil)
						}
						return xerrors.Join(err, other.Close())
					}()
				}),
			)
			done := make(chan error, 1)
			go func() { done <- change(ctx) }()
			Eventually(done, 5*time.Second).Should(Receive(Succeed()))
			Eventually(called).Should(Receive(Succeed()))
		},
			Entry("a commit with a held channel", func(ctx context.Context) error {
				keys := []cesium.ChannelKey{clock, data, held}
				w, err := open(ctx, keys)
				if err != nil {
					return err
				}
				if _, _, err = w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(2, 3),
					telem.NewSeriesV[int64](1, 2),
					telem.NewSeriesV[int64](1, 2),
				}), nil); err == nil {
					// A write that skips held and lands in the others holds it.
					_, _, err = w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
						telem.NewSeriesSecondsTSV(4),
						telem.NewSeriesV[int64](3),
						telem.NewSeriesV[int64](3),
					}), func(k cesium.ChannelKey) bool { return k == held })
				}
				if err == nil {
					_, _, err = w.Commit(ctx, nil)
				}
				return xerrors.Join(err, w.Close())
			}),
			Entry("a held commit of the clock", func(ctx context.Context) error {
				keys := []cesium.ChannelKey{clock, data}
				w, err := open(ctx, keys)
				if err != nil {
					return err
				}
				if _, _, err = w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(2, 3),
					telem.NewSeriesV[int64](1, 2),
				}), nil); err == nil {
					// A commit that skips the clock commits nothing.
					_, _, err = w.Commit(
						ctx,
						func(k cesium.ChannelKey) bool { return k == clock },
					)
				}
				if err == nil {
					err = w.CommitHeld(ctx, keys)
				}
				return xerrors.Join(err, w.Close())
			}),
		)
	})
})
