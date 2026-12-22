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
	"reflect"
	"runtime"
	"slices"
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
	. "github.com/synnaxlabs/x/testutil"
)

// The step functions of the owners, as the executor of the DB gets them.
const (
	stateStep      = "cesium/internal/state.(*State).run-fm"
	logStep        = "cesium/internal/log.(*Log).run-fm"
	checkpointStep = "cesium/internal/checkpoint.(*Owner).run-fm"
)

// stepRecorder is an executor that runs each function on a goroutine, and records the
// name of each function in the order of the calls.
type stepRecorder struct {
	mu    sync.Mutex
	names []string
}

func (r *stepRecorder) exec(f func()) {
	name := runtime.FuncForPC(reflect.ValueOf(f).Pointer()).Name()
	r.mu.Lock()
	r.names = append(r.names, name)
	r.mu.Unlock()
	go f()
}

// last returns the index of the last call of step, or -1.
func (r *stepRecorder) last(step string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, name := range slices.Backward(r.names) {
		if strings.HasSuffix(name, step) {
			return i
		}
	}
	return -1
}

var _ = Describe("The stop of Run on the pointer log", func() {
	It("Should stop the state, then the log, then the checkpointer, and end the log "+
		"with a clean mark", func(ctx SpecContext) {
		fs, rec := xfs.NewMem(), &stepRecorder{}
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			cesium.WithPointerLog(),
			cesium.WithExecutor(rec.exec),
			cesium.WithLogDeleteReserve(log.MinDeleteReserve),
			cesium.WithLogFileSize(8*log.MinDeleteReserve),
		))
		runCtx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		ran := make(chan error, 1)
		go func() { ran <- db.Run(runCtx) }()
		ch := testutil.Channel{
			Key:      GenerateChannelKey(),
			IsIndex:  true,
			DataType: telem.TimestampT,
		}
		Expect(write(
			ctx,
			db,
			telem.SecondTS,
			telem.UnaryFrame(ch.Key, telem.NewSeriesSecondsTSV(1)),
			ch,
		)).To(Succeed())
		cancel()
		Eventually(ran).Should(Receive(Succeed()))
		Expect(db.Close(ctx)).To(Succeed())
		st, lg, ck := rec.last(stateStep), rec.last(logStep), rec.last(checkpointStep)
		Expect(st).To(BeNumerically(">=", 0))
		Expect(lg).To(BeNumerically(">", st))
		Expect(ck).To(BeNumerically(">", lg))
		Expect(brkView(log.Name(1), brkReadFile(fs, log.Name(1))).clean).To(BeTrue())
	})
})
