// Copyright 2027 Synnax Labs, Inc.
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
	"testing"
	"testing/synctest"

	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

// The channels of TestCanceledOpenKeepsNoClaim, each source on the index before it.
const (
	cancelIndex cesium.ChannelKey = iota + 1
	cancelWaits
	cancelFree
	cancelSource
	cancelOtherIndex
	cancelOtherSource
)

// openTwoClocks opens a database in memory that records two clocks, and returns the
// reads of its disk, which can be held.
func openTwoClocks(ctx context.Context, g *WithT) (*cesium.DB, *shutdownReads) {
	reads := &shutdownReads{}
	reads.armed.Store(true)
	db, err := cesium.Open(
		ctx,
		"",
		cesium.WithFS(shutdownDisk{fs.NewMem(), reads}),
		cesium.WithLogFileSize(minLogFileSize),
		cesium.WithClockKeys((&clockLease{}).take),
	)
	g.Expect(err).NotTo(HaveOccurred())
	db.SetRecordedClocks([]cesium.ChannelKey{cancelIndex, cancelOtherIndex})
	return db, reads
}

// commitTwoClocks commits a source on each of the two clocks, and returns the types of
// every channel.
func commitTwoClocks(
	ctx context.Context,
	g *WithT,
	db *cesium.DB,
) map[cesium.ChannelKey]telem.DataType {
	types := testutil.Types(withIndex(cancelIndex, cancelWaits, telem.Int64T)...)
	types[cancelFree] = telem.Int64T
	types[cancelSource] = telem.Int64T
	types[cancelOtherSource] = telem.Int64T
	types[cancelOtherIndex] = telem.TimestampT
	g.Expect(commitOn(ctx, db, cancelIndex, 10*telem.SecondTS, types, telem.MultiFrame(
		[]cesium.ChannelKey{cancelIndex, cancelWaits, cancelSource},
		[]telem.Series{
			telem.NewSeriesSecondsTSV(10, 11, 12),
			telem.NewSeriesV[int64](1, 2, 3),
			telem.NewSeriesV[int64](1, 2, 3),
		},
	))).To(Succeed())
	g.Expect(commitOn(ctx, db, cancelOtherIndex, 10*telem.SecondTS, types,
		telem.MultiFrame(
			[]cesium.ChannelKey{cancelOtherIndex, cancelOtherSource},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV[int64](1, 2, 3),
			},
		))).To(Succeed())
	return types
}

// synctest needs a testing.T to wait until the open of the second group blocks. Each
// group has a source, so the open picks no clock and opens the first group at once.
func TestCanceledOpenKeepsNoClaim(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g, ctx := NewWithT(t), t.Context()
		db, reads := openTwoClocks(ctx, g)
		runCtx, stop := context.WithCancel(ctx)
		ran := make(chan error, 1)
		go func() { ran <- db.Run(runCtx) }()
		types := commitTwoClocks(ctx, g, db)

		// The delete claims cancelWaits before it reads the stamps of the index.
		held := reads.hold()
		deleted := make(chan error, 1)
		go func() {
			tr := (11 * telem.SecondTS).Range(12 * telem.SecondTS)
			keys := []cesium.ChannelKey{cancelWaits}
			deleted <- db.DeleteTimeRange(ctx, keys, nil, tr)
		}()
		synctest.Wait()
		g.Expect(held.name).To(HavePrefix("1/"))

		cfg := cesium.WriterConfig{
			Groups: []cesium.Group{
				{TimeOf: cancelSource, Keys: []cesium.ChannelKey{cancelFree}},
				{TimeOf: cancelOtherSource, Keys: []cesium.ChannelKey{cancelWaits}},
			},
			Types: types,
			Start: 11 * telem.SecondTS,
		}
		openCtx, cancel := context.WithCancel(ctx)
		opened := make(chan error, 1)
		go func() {
			_, err := db.OpenWriter(openCtx, cfg)
			opened <- err
		}()
		synctest.Wait()
		g.Expect(opened).NotTo(Receive())
		cancel()
		synctest.Wait()
		g.Expect(opened).To(Receive(MatchError(context.Canceled)))

		// A writer of cancelFree that stayed open would claim the time from 11 s, and
		// a bounded writer cannot start inside that claim.
		cfg.Groups, cfg.Bounded, cfg.Start = cfg.Groups[:1], true, 12*telem.SecondTS
		w, err := db.OpenWriter(ctx, cfg)
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(w.Close(ctx)).To(Succeed())
		close(held.resume)
		synctest.Wait()
		g.Expect(deleted).To(Receive(Succeed()))
		stop()
		synctest.Wait()
		g.Expect(ran).To(Receive(Succeed()))
		g.Expect(db.Close(ctx)).To(Succeed())
	})
}
