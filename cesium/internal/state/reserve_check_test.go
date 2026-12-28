// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state_test

import (
	"context"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a Reserve on a full log", func() {
	It("Should keep the state when a Reserve fails on a full log and the Create that "+
		"uses its value lands in the next log", func() {
		fs := xfs.NewMem()
		Expect(log.Prepare(fs, 1, logSize)).To(Succeed())
		var (
			room atomic.Bool
			made atomic.Int32
		)
		// The disk has no room for the next log until room is set.
		st, l, _ := runLogged(fs, func(next uint64) error {
			if !room.Load() {
				return errors.New("no space left on device")
			}
			made.Add(1)
			return log.Prepare(fs, next, logSize)
		})
		// Fill log 1 until not even an entry of one record fits.
		key := uint32(1_000_000)
		for _, n := range []int{20_000, 4_000, 800, 160, 32, 8, 1} {
			for {
				var e log.Entry
				for range n {
					e.Add(&log.Intent{Key: key})
					key++
				}
				if _, err := l.Append(&e).Wait(); err != nil {
					Expect(err).To(MatchError(ContainSubstring("log file is full")))
					break
				}
			}
		}
		w := MustSucceed(
			st.OpenWriter(context.Background(), clockWriter(100, false, 5)),
		)
		// The Reserve of this identity reaches a full log, so no value is given out.
		Expect(w.NewSegment(5)).Error().
			To(MatchError(ContainSubstring("log file is full")))
		// Space frees up. The writer asks again, and logs its Create until the log
		// takes it.
		room.Store(true)
		var id uint64
		Eventually(func() error {
			var err error
			id, err = w.NewSegment(5)
			return err
		}).WithTimeout(10 * time.Second).Should(Succeed())
		Eventually(func() error {
			_, err := appendTo(l, create(id, 5, 5)).Wait()
			return err
		}).Should(Succeed())
		Expect(made.Load()).To(BeNumerically(">=", 1))
		MustSucceed(st.Snapshot())
		Expect(st.Err()).To(Succeed())
	})
})
