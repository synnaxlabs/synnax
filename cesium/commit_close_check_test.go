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
	"reflect"
	"runtime"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a synced entry whose state step runs after the stop of Run "+
	"starts", func() {
	isStateStep := func(f func()) bool {
		name := runtime.FuncForPC(reflect.ValueOf(f).Pointer()).Name()
		return strings.HasSuffix(name, "internal/state.(*State).run-fm")
	}

	It("Should keep the records of the entry until the state applies them, stop with "+
		"no error, and read the entry at the next Open", func(ctx SpecContext) {
		var (
			mu    sync.Mutex
			armed bool
			held  func()
		)
		exec := func(f func()) {
			mu.Lock()
			if armed && held == nil && isStateStep(f) {
				held = f
				mu.Unlock()
				return
			}
			mu.Unlock()
			go f()
		}
		release := func() {
			mu.Lock()
			f := held
			held, armed = nil, false
			mu.Unlock()
			go f()
		}
		fs := xfs.NewMem()
		db := openDBOnFS(ctx, fs, cesium.WithPointerLog(), cesium.WithExecutor(exec))
		stop := StartRun(db.Run)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		types := testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    10 * telem.SecondTS,
			Types:    types,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11, 12),
			telem.NewSeries([]int64{10, 11, 12}),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		mu.Lock()
		armed = true
		mu.Unlock()
		// The log hands the records of the entry to the state before it answers the
		// Sync, and the executor holds the step of the state that applies them.
		Expect(w.Sync(ctx)).To(Succeed())
		Eventually(func() bool {
			mu.Lock()
			defer mu.Unlock()
			return held != nil
		}).Should(BeTrue())
		stopped := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(stopped)
			stop()
		}()
		Consistently(stopped).WithTimeout(50 * time.Millisecond).ShouldNot(BeClosed())
		release()
		Eventually(stopped).Should(BeClosed())
		Expect(w.Close(ctx)).To(MatchError(cesium.ErrDBClosed))
		Expect(db.Close(ctx)).To(Succeed())

		re := openDBOnFS(ctx, fs, cesium.WithPointerLog())
		stopRe := StartRun(re.Run)
		DeferCleanup(func(ctx SpecContext) {
			stopRe()
			Expect(re.Close(ctx)).To(Succeed())
		})
		fr := MustSucceed(re.Read(ctx, telem.TimeRangeMax, data))
		Expect(fr.Get(data).Series).To(HaveLen(1))
		Expect(fr.Get(data).Series[0]).To(MatchSeriesDataV[int64](10, 11, 12))
	})
})
