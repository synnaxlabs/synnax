// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"context"
	"reflect"
	"runtime"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// The step functions of the owners, as the executor gets them.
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

// last returns the index of the last call of the step of an owner, or -1.
func (r *stepRecorder) last(step string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.names) - 1; i >= 0; i-- {
		if strings.HasSuffix(r.names[i], step) {
			return i
		}
	}
	return -1
}

var _ = Describe("The stop of the engine", func() {
	var (
		fs     xfs.FS
		rec    *stepRecorder
		db     *DB
		cancel context.CancelFunc
		ran    chan error
	)
	BeforeEach(func(ctx SpecContext) {
		fs, rec = xfs.NewMem(), &stepRecorder{}
		db = MustSucceed(Open(
			ctx,
			"",
			WithFS(fs),
			WithPointerLog(),
			WithExecutor(rec.exec),
			WithLogDeleteReserve(log.MinDeleteReserve),
			WithLogFileSize(8*log.MinDeleteReserve),
		))
		var runCtx context.Context
		runCtx, cancel = context.WithCancel(context.Background())
		DeferCleanup(cancel)
		ran = make(chan error, 1)
		go func() { ran <- db.Run(runCtx) }()
		Expect(db.CreateChannel(ctx, Channel{
			Key:      1,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
	})

	// expectOrdered checks that the last step of the state comes before the last step
	// of the log, and that one before the last step of the checkpointer, and that the
	// log ends with a clean mark.
	expectOrdered := func() {
		GinkgoHelper()
		st, lg, ck := rec.last(stateStep), rec.last(logStep), rec.last(checkpointStep)
		Expect(st).To(BeNumerically(">=", 0))
		Expect(lg).To(BeNumerically(">", st))
		Expect(ck).To(BeNumerically(">", lg))
		r := &recovery{fs: fs, logSize: 8 * log.MinDeleteReserve}
		MustSucceed(r.list())
		Expect(r.checkLogs()).To(Succeed())
		MustSucceed(r.pickHead())
		Expect(r.replay(func(uint64, []log.Record) error { return nil })).To(Succeed())
		Expect(r.clean).To(BeTrue())
	}

	It("Should stop the state, then the log, then the checkpointer when the context "+
		"of Run ends", func(ctx SpecContext) {
		cancel()
		Eventually(ran).Should(Receive(Succeed()))
		Expect(db.Close(ctx)).To(Succeed())
		expectOrdered()
	})

	It("Should stop the log, then the checkpointer, in order when the state fails",
		func(ctx SpecContext) {
			Eventually(db.engine.ready).Should(BeClosed())
			Expect(db.engine.state.Durable(1<<40, nil)).To(Succeed())
			failed := MatchError(ContainSubstring("follows entry"))
			Eventually(ran).Should(Receive(failed))
			Expect(db.Close(ctx)).To(failed)
			expectOrdered()
		})
})
