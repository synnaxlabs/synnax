// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log_test

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/testutil/opfs"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Switch failure check", func() {
	It("Should not switch to the next log after the frame before the switch fails its "+
		"sync", func() {
		fs := opfs.New(xfs.NewMem(), "write", "sync", "syncdir")
		Expect(log.Prepare(fs, generation, logSize)).To(Succeed())
		calls := &switches{}
		prepared := make(chan uint64, 4)
		var l *log.Log
		l = MustSucceed(log.Start(log.Config{
			FS:        fs,
			Executor:  goExec,
			OnDurable: noDurable,
			OnRefused: func([]log.Record, error) {},
			Prepare: func(next uint64) {
				calls.prepare(next)
				go func() {
					l.Prepared(next, log.Prepare(fs, next, logSize))
					prepared <- next
				}()
			},
			OnSwitched:    calls.onSwitched,
			DB:            db,
			Generation:    generation,
			Sequence:      5,
			DeleteReserve: reserve,
		}))
		ran := make(chan error, 1)
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		go func() { ran <- l.Run(ctx) }()
		// A loaded host can take seconds to fill the next log with zeros.
		Eventually(prepared).WithTimeout(10 * time.Second).
			Should(Receive(Equal(uint64(generation + 1))))
		// Two frames end past half, so the frame of a small entry and a quarter crosses
		// three quarters.
		for range 2 {
			MustSucceed(l.Append(bigEntry(logSize / 4)).Wait())
		}
		// The idle log then writes and syncs a mark, a frame with no entry. Its sync
		// must end before the hold, so that the held sync is the one of the next frame.
		mark := fmt.Sprintf(" %d", log.FrameHeaderSize)
		Eventually(func(g Gomega) {
			ops := fs.Ops()
			g.Expect(len(ops)).To(BeNumerically(">=", 2))
			g.Expect(ops[len(ops)-2]).To(HavePrefix("write " + logName))
			g.Expect(ops[len(ops)-2]).To(HaveSuffix(mark))
			g.Expect(ops[len(ops)-1]).To(Equal("sync " + logName))
		}).Should(Succeed())
		fs.Hold()
		first := l.Append(of(&log.Drop{Key: 1}))
		Eventually(fs.Held()).Should(Receive(Equal(logName)))
		small := l.Append(of(&log.Drop{Key: 2}))
		quarter := l.Append(bigEntry(logSize / 4))
		eio := errors.New("input/output error")
		fs.FailSync(logName, eio)
		fs.Free()
		Expect(first.Wait()).To(Equal(uint64(7)))
		failed := SatisfyAll(
			MatchError(eio),
			MatchError(ContainSubstring(
				"log 3 failed, and no entry is durable until a restart",
			)),
		)
		Expect(small.Wait()).Error().To(failed)
		Expect(quarter.Wait()).Error().To(failed)
		Expect(l.Close()).To(failed)
		Eventually(ran).Should(Receive())
		_, switched := calls.get()
		Expect(switched).To(BeEmpty())
	})
})
