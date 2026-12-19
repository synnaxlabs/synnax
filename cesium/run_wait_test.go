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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Calls on a pointer-log DB that does not run", func() {
	var db *cesium.DB
	BeforeEach(func() {
		DeferCleanup(func() { db = nil })
	})
	BeforeEach(func() { DeferCleanup(func() { db = nil }) })
	BeforeEach(func(ctx SpecContext) {
		db = MustOpenContext(
			cesium.Open(
				ctx,
				"",
				cesium.WithFS(xfs.NewMem()),
				cesium.WithPointerLog(),
				cesium.WithLogFileSize(minLogFileSize),
			),
		)
		DeferCleanup(func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) })
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key: 1, IsIndex: true, DataType: telem.TimestampT,
		})).To(Succeed())
	})

	It("Should return the error of the caller's context from a writer open at its "+
		"deadline", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{1},
			Clock:    1,
			Start:    telem.SecondTS,
		})).Error().To(MatchError(context.DeadlineExceeded))
	})

	It("Should delete once Run starts, after a Delete that waits for it", func(
		ctx SpecContext,
	) {
		deleted := make(chan error, 1)
		go func() { deleted <- db.Delete([]cesium.ChannelKey{1}) }()
		Consistently(deleted).WithTimeout(100 * time.Millisecond).ShouldNot(Receive())
		stop := GoRun(ctx, db.Run)
		Eventually(deleted).Should(Receive(Succeed()))
		Expect(db.RetrieveChannel(ctx, 1)).Error().
			To(MatchError(cesium.ErrChannelNotFound))
		Expect(stop()).To(Succeed())
	})

	It(
		"Should return ErrDBClosed from a Delete that waits for Run, at a Close",
		func(ctx SpecContext) {
			deleted := make(chan error, 1)
			go func() { deleted <- db.Delete([]cesium.ChannelKey{1}) }()
			Consistently(
				deleted,
			).WithTimeout(100 * time.Millisecond).
				ShouldNot(Receive())
			Expect(db.Close(ctx)).To(Succeed())
			Eventually(deleted).Should(Receive(MatchError(cesium.ErrDBClosed)))
		},
	)
})
