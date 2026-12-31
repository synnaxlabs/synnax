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
	"testing"
	"testing/synctest"

	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
)

// synctest needs a testing.T to wait until the open of the second group blocks.
func TestCanceledOpenKeepsNoClaim(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const index, waits, free = 1, 2, 3
		g, ctx := NewWithT(t), t.Context()
		disk := fstestutil.Intercept(xfs.NewMem())
		db, err := cesium.Open(
			ctx,
			"",
			cesium.WithFS(disk),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithClockKeys((&clockLease{}).take),
		)
		g.Expect(err).NotTo(HaveOccurred())
		db.SetRecordedClocks([]cesium.ChannelKey{index})
		runCtx, stop := context.WithCancel(ctx)
		ran := make(chan error, 1)
		go func() { ran <- db.Run(runCtx) }()
		types := testutil.Types(withIndex(index, waits, telem.Int64T)...)
		types[free] = telem.Int64T
		g.Expect(commitOn(ctx, db, index, 10*telem.SecondTS, types, telem.MultiFrame(
			[]cesium.ChannelKey{index, waits},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV[int64](1, 2, 3),
			},
		))).To(Succeed())

		// The delete holds its claim of waits at its first segment read.
		held := disk.Hold(nth(1, segmentRead))
		deleted := make(chan error, 1)
		go func() {
			tr := (11 * telem.SecondTS).Range(12 * telem.SecondTS)
			keys := []cesium.ChannelKey{waits}
			deleted <- db.DeleteTimeRange(ctx, keys, nil, tr)
		}()
		synctest.Wait()
		g.Expect(held.Held).To(BeClosed())

		cfg := cesium.WriterConfig{
			Groups: []cesium.Group{
				{Keys: []cesium.ChannelKey{free}},
				{Keys: []cesium.ChannelKey{waits}},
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

		cfg.Groups = cfg.Groups[:1]
		w, err := db.OpenWriter(ctx, cfg)
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(w.Close(ctx)).To(Succeed())
		held.Release()
		synctest.Wait()
		g.Expect(deleted).To(Receive(Succeed()))
		stop()
		synctest.Wait()
		g.Expect(ran).To(Receive(Succeed()))
		g.Expect(db.Close(ctx)).To(Succeed())
	})
}
