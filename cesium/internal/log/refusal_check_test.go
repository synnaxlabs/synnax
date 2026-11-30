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
	"encoding/binary"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Log refusal check", func() {
	It("Should take a Commit after an entry with no Commit that does not fit", func() {
		fs := xfs.NewMem()
		Expect(log.Prepare(fs, generation, logSize)).To(Succeed())
		// The next log is never ready, so the log refuses what does not fit in it.
		l := MustSucceed(log.Start(log.Config{
			FS:         fs,
			Executor:   goExec,
			OnDurable:  noDurable,
			OnRefused:  func([]log.Record, error) {},
			Prepare:    func(uint64) {},
			OnSwitched: func(uint64) {},
			DB:         db,
			Generation: generation,
			Sequence:   5,
		}))
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		ran := make(chan error, 1)
		go func() { ran <- l.Run(ctx) }()
		Expect(l.Append(bigEntry(logSize)).Wait()).Error().To(MatchError(
			fmt.Sprintf("an entry of %d bytes %s", logSize, full),
		))
		Expect(l.Append(commitEntry(64)).Wait()).To(Equal(uint64(5)))
		Expect(l.Close()).To(Succeed())
		Eventually(ran).Should(Receive(BeNil()))
	})

	It("Should read a header copy that fails its check as corrupt, also when its "+
		"version is unknown", func() {
		b := header.Encode(0)
		binary.LittleEndian.PutUint16(b[8:], 2)
		_, err := log.DecodeHeader(b, db, generation, 0)
		Expect(err).To(MatchError(place.ErrCorrupt))
		Expect(err).To(MatchError(ContainSubstring(
			"log header at 0 fails its check for generation 3",
		)))
		Expect(err).ToNot(MatchError(log.ErrUnknown))
	})

	DescribeTable(
		"Should refuse a header copy of another database or generation as one that "+
			"fails its check",
		func(change func(*log.Header)) {
			h := header
			change(&h)
			Expect(log.DecodeHeader(h.Encode(0), db, generation, 0)).Error().
				To(SatisfyAll(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring(
						"log header at 0 fails its check for generation 3",
					)),
				))
		},
		Entry("another database", func(h *log.Header) { h.DB = 1 }),
		Entry("another generation", func(h *log.Header) { h.Generation = 4 }),
	)
})
