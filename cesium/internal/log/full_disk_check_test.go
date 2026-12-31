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
	"math/rand/v2"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	. "github.com/synnaxlabs/x/testutil"
)

// entryCount returns the number of entries in the frames of the log file in fs.
func entryCount(fs xfs.FS) int {
	GinkgoHelper()
	n := 0
	for _, f := range walk(fileBytes(fs)) {
		n += int(f.Count)
	}
	return n
}

var _ = Describe("Full disk check", func() {
	for k := range uint64(32) {
		It(fmt.Sprintf("Should fill a log on a full disk with no growth, and keep "+
			"every acked entry through a crash, run key %d", k), func() {
			fs := MustSucceed(fault.New(fault.Config{RunKey: k, Capacity: logSize}))
			Expect(log.Prepare(fs, generation, logSize)).To(Succeed())
			// The disk has no room for the next log file, so each Prepare fails.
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
				Sequence:      1,
				DeleteReserve: reserve,
			}))
			// The sync errors start after the setup, so every run key fills the log.
			Expect(fs.Arm(fault.Config{SyncErrorRate: []float64{0, 0.03}[k%2]})).
				To(Succeed())
			ctx, cancel := context.WithCancel(context.Background())
			DeferCleanup(cancel)
			ran := make(chan error, 1)
			go func() { ran <- l.Run(ctx) }()
			rng := rand.New(rand.NewPCG(k, k^0x9E3779B97F4A7C15))
			var (
				acked, full int
				failed      error
				acks        []log.Ack
			)
			wait := func() {
				for _, a := range acks {
					if _, err := a.Wait(); err == nil {
						acked++
					} else if strings.Contains(err.Error(), "log file is full") {
						full++
					} else {
						failed = err
					}
				}
				acks = acks[:0]
			}
			for i := range 400 {
				n := 48 + 8*rng.IntN(64)
				if rng.IntN(3) == 0 {
					n = 48 + 8*rng.IntN(2_000)
				}
				entry := bigEntry
				if rng.IntN(2) == 0 {
					entry = commitEntry
				}
				acks = append(acks, l.Append(entry(n)))
				if rng.IntN(3) == 0 {
					wait()
				}
				if i%50 == 49 {
					wait()
					img := MustSucceed(fs.Crash(fault.CrashConfig{
						RunKey:           k + uint64(i),
						DataSurvivalRate: 0.5,
						TornRate:         0.5,
					}))
					Expect(entryCount(img)).To(BeNumerically(">=", acked))
				}
			}
			wait()
			cancel()
			var runErr error
			Eventually(ran).Should(Receive(&runErr))
			if failed == nil {
				Expect(runErr).ToNot(HaveOccurred())
				Expect(full).To(BeNumerically(">", 100), "the log fills")
				frames := walk(fileBytes(fs))
				Expect(frames[len(frames)-1].Clean).To(BeTrue())
			} else {
				// A failed sync fails the log, which Run returns as it stops.
				Expect(runErr).To(MatchError(failed))
			}
			Expect(MustSucceed(fs.Stat(logName)).Size()).To(Equal(int64(logSize)))
			Expect(entryCount(fs)).To(BeNumerically(">=", acked))
		})
	}
})
