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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xerrors "github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("History handlers that call the DB", func() {
	var (
		db         *cesium.DB
		key, other cesium.ChannelKey
	)
	BeforeEach(func() {
		DeferCleanup(func() { db = nil })
	})
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, xfs.NewMem())
		key, other = GenerateChannelKey(), GenerateChannelKey()
		for _, k := range []cesium.ChannelKey{key, other} {
			ch := testutil.Channel{Key: k, IsIndex: true, DataType: telem.TimestampT}
			Expect(writeSeries(
				ctx, db,
				k,
				10*telem.SecondTS,
				telem.NewSeriesSecondsTSV(10, 11),
				ch,
			)).To(Succeed())
			Expect(writeSeries(
				ctx, db,
				k,
				0,
				telem.NewSeriesSecondsTSV(0, 1),
				ch,
			)).To(Succeed())
		}
	})
	written := (10 * telem.SecondTS).Range(11 * telem.SecondTS)
	// The writer of a backfill claims back to the sample at 1 s, and a delete that
	// reaches the claim of an open writer fails.
	earliest := telem.TimeStamp(0).Range(telem.SecondTS)
	calls := map[string]func(context.Context, cesium.HistoryChange) error{
		"a read of the changed range": func(
			ctx context.Context,
			c cesium.HistoryChange,
		) error {
			_, err := db.Read(ctx, c.TimeRange, c.Key)
			return err
		},
		"a list of the stored keys": func(context.Context, cesium.HistoryChange) error {
			_, err := db.Keys()
			return err
		},
		"a delete of the changed channel's data before the change": func(
			ctx context.Context,
			c cesium.HistoryChange,
		) error {
			return db.DeleteTimeRange(ctx, []cesium.ChannelKey{c.Key}, nil, earliest)
		},
		"a delete of another channel": func(
			ctx context.Context,
			_ cesium.HistoryChange,
		) error {
			return db.DeleteTimeRange(ctx, []cesium.ChannelKey{other}, nil, written)
		},
	}
	changes := map[string]func(context.Context) error{
		"a backfill write": func(ctx context.Context) error {
			return writeSeries(
				ctx, db,
				key,
				2*telem.SecondTS,
				telem.NewSeriesSecondsTSV(2, 3),
				testutil.Channel{Key: key, IsIndex: true, DataType: telem.TimestampT},
			)
		},
		"a backfill commit that persists the index": func(ctx context.Context) error {
			w, err := db.OpenWriter(ctx, cesium.WriterConfig{
				Start:    2 * telem.SecondTS,
				Channels: []cesium.ChannelKey{key},
				Types:    map[cesium.ChannelKey]telem.DataType{key: telem.TimestampT},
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
			return xerrors.Join(err, w.Close(ctx))
		},
		"a delete": func(ctx context.Context) error {
			return db.DeleteTimeRange(ctx, []cesium.ChannelKey{key}, nil, written)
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
})
