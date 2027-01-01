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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Refusal for space", func() {
	// start starts a log whose next log fails each Prepare, as on a full disk, so it
	// refuses what does not fit in it, and returns its close, which expects Run to
	// return nil.
	start := func() (*log.Log, func()) {
		GinkgoHelper()
		fs := xfs.NewMem()
		Expect(log.Prepare(fs, generation, logSize)).To(Succeed())
		var l *log.Log
		l = MustSucceed(log.Start(log.Config{
			FS:        fs,
			Executor:  goExec,
			OnDurable: noDurable,
			OnRefused: func([]log.Record, error) {},
			Prepare: func(next uint64) {
				go l.Prepared(next, errors.New("no space for the next log"))
			},
			OnSwitched:    func(uint64) {},
			DB:            db,
			Generation:    generation,
			Sequence:      5,
			DeleteReserve: reserve,
		}))
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		ran := make(chan error, 1)
		go func() { ran <- l.Run(ctx) }()
		return l, func() {
			GinkgoHelper()
			cancel()
			Eventually(ran).Should(Receive(BeNil()))
		}
	}

	It("Should refuse a Commit after a fenced entry with no Commit that does not fit",
		func() {
			l, closeLog := start()
			Expect(l.Append(bigEntry(logSize)).Wait()).Error().To(MatchError(
				fmt.Sprintf("an entry of %d bytes %s", logSize, full),
			))
			Expect(l.Append(commitEntry(64)).Wait()).Error().To(MatchError(
				ContainSubstring(
					"log 3 refuses each fenced entry after one that did not fit",
				),
			))
			closeLog()
		},
	)

	It("Should take a Commit after a delete entry that does not fit", func() {
		l, closeLog := start()
		Expect(l.Append(deleteEntry(logSize)).Wait()).Error().To(MatchError(
			fmt.Sprintf("an entry of %d bytes %s", logSize, full),
		))
		Expect(l.Append(commitEntry(64)).Wait()).To(Equal(uint64(5)))
		closeLog()
	})
})
