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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a writer commit that the closing state refuses", func() {
	// stateClosing is true once a goroutine waits in the Close of the state, which
	// refuses each later call.
	stateClosing := func() bool {
		buf := make([]byte, 1<<20)
		buf = buf[:runtime.Stack(buf, true)]
		for g := range strings.SplitSeq(string(buf), "\n\n") {
			lines := strings.SplitN(g, "\n", 3)
			if len(lines) >= 2 &&
				strings.Contains(lines[0], "[chan receive") &&
				strings.Contains(lines[1], "internal/state.(*State).Close(") {
				return true
			}
		}
		return false
	}
	isStateStep := func(f func()) bool {
		name := runtime.FuncForPC(reflect.ValueOf(f).Pointer()).Name()
		return strings.HasSuffix(name, "internal/state.(*State).run-fm")
	}

	DescribeTable("Should keep the records of a synced entry until the state applies "+
		"them, close with no error, and read the entry at the next Open", func(
		ctx SpecContext,
		before bool,
	) {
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
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    10 * telem.SecondTS,
		}))
		write := func(seconds ...telem.TimeStamp) {
			GinkgoHelper()
			values := make([]int64, len(seconds))
			for i, s := range seconds {
				values[i] = int64(s)
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(seconds...),
				telem.NewSeries(values),
			}), nil))
		}
		write(10, 11, 12)
		MustSucceed2(w.Commit(ctx, nil))
		mu.Lock()
		armed = true
		mu.Unlock()
		// The log hands the records of the entry to the state before it answers the
		// Sync, and the executor holds the step of the state that applies them.
		Expect(w.Sync()).To(Succeed())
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
		Eventually(stateClosing).Should(BeTrue())
		write(20, 21, 22)
		if before {
			release()
		}
		Expect(w.Commit(ctx, nil)).Error().
			To(MatchError(ContainSubstring("state is closed")))
		if !before {
			release()
		}
		Eventually(stopped).Should(BeClosed())
		Expect(w.Close()).To(MatchError(ContainSubstring("state is closed")))
		Expect(db.Close()).To(Succeed())

		re := openDBOnFS(ctx, fs, cesium.WithPointerLog())
		stopRe := StartRun(re.Run)
		DeferCleanup(func() {
			stopRe()
			Expect(re.Close()).To(Succeed())
		})
		fr := MustSucceed(re.Read(ctx, telem.TimeRangeMax, data))
		Expect(fr.Get(data).Series).To(HaveLen(1))
		Expect(fr.Get(data).Series[0]).To(MatchSeriesDataV[int64](10, 11, 12))
	},
		Entry("when the state applies the entry after the refusal", false),
		Entry("when the state applies the entry while the writer commits", true),
	)
})
