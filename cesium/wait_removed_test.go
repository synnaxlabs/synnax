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
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("WaitRemoved", func() {
	var (
		fs        *refuseFS
		db        *cesium.DB
		stop      func()
		errs      chan error
		idx, data cesium.ChannelKey
		chs       []testutil.Channel
	)
	BeforeEach(func(ctx SpecContext) {
		fs, errs = newRefuseFS(xfs.NewMem()), make(chan error, 10)
		db = DeferCloseContext(openDBOnFS(
			ctx,
			fs,
			cesium.WithErrorHandler(func(err error) { errs <- err }),
		))
		stop = StartRun(db.Run)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		chs = withIndex(idx, data, telem.Int64T)
		Expect(write(ctx, db, telem.SecondTS, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(1, 2),
				telem.NewSeriesV[int64](1, 2),
			},
		), chs...)).To(Succeed())
	})
	// wait calls WaitRemoved on keys in a goroutine, and returns the channel that gets
	// its error.
	wait := func(ctx context.Context, keys ...cesium.ChannelKey) chan error {
		waited := make(chan error, 1)
		go func() { waited <- db.WaitRemoved(ctx, keys) }()
		return waited
	}
	dirOf := func(key cesium.ChannelKey) string { return strconv.Itoa(int(key)) }

	It(
		"Should return at once for a key with no pending removal",
		func(ctx SpecContext) {
			Expect(db.WaitRemoved(ctx, []cesium.ChannelKey{data})).To(Succeed())
		},
	)

	It("Should return a failed removal from before the call, until a later delete "+
		"of the key asks for its removal again", func(ctx SpecContext) {
		dir := dirOf(data)
		fs.prefix.Store(&dir)
		Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
		Eventually(errs).Should(Receive(MatchError(errRemoveRefused)))
		Expect(db.WaitRemoved(ctx, []cesium.ChannelKey{idx, data})).To(SatisfyAll(
			MatchError(errRemoveRefused),
			beMarked(cesium.ErrRemoveFailed),
		))
		fs.prefix.Store(nil)
		Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
		Expect(db.WaitRemoved(ctx, []cesium.ChannelKey{data})).To(Succeed())
		// The removal of a dropped directory can end after WaitRemoved.
		Eventually(func() (bool, error) { return fs.Exists(dir) }).Should(BeFalse())
	})

	It("Should report the new attempt of a failed removal that a delete asks for "+
		"together with a live channel", func(ctx SpecContext) {
		other := GenerateChannelKey()
		Expect(writeSeries(
			ctx,
			db,
			other,
			telem.SecondTS,
			telem.NewSeriesV[int64](1, 2),
			append(
				chs,
				testutil.Channel{Key: other, Index: idx, DataType: telem.Int64T},
			)...,
		)).To(Succeed())
		dir := dirOf(data)
		fs.prefix.Store(&dir)
		Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
		Eventually(errs).Should(Receive(MatchError(errRemoveRefused)))
		fs.prefix.Store(nil)
		Expect(db.Delete([]cesium.ChannelKey{data, other})).To(Succeed())
		Expect(db.WaitRemoved(ctx, []cesium.ChannelKey{data, other})).To(Succeed())
		Eventually(func() (bool, error) { return fs.Exists(dir) }).Should(BeFalse())
	})

	It("Should not end the wait on a failed removal of another key", func(
		ctx SpecContext,
	) {
		dir := dirOf(data)
		fs.prefix.Store(&dir)
		other := GenerateChannelKey()
		Expect(writeSeries(
			ctx,
			db,
			other,
			telem.SecondTS,
			telem.NewSeriesSecondsTSV(1),
			testutil.Channel{Key: other, IsIndex: true, DataType: telem.TimestampT},
		)).To(Succeed())
		Expect(db.Delete([]cesium.ChannelKey{data, other})).To(Succeed())
		Eventually(errs).Should(Receive(MatchError(errRemoveRefused)))
		Expect(db.WaitRemoved(ctx, []cesium.ChannelKey{other})).To(Succeed())
		Eventually(func() (bool, error) { return fs.Exists(dirOf(other)) }).
			Should(BeFalse())
	})

	It("Should return the failed removal of a data channel while the index waits for "+
		"it, until a later delete asks for the removal again", func(ctx SpecContext) {
		keys := []cesium.ChannelKey{idx, data}
		dir := dirOf(data)
		fs.prefix.Store(&dir)
		Expect(db.Delete(keys)).To(Succeed())
		Eventually(errs).Should(Receive(MatchError(errRemoveRefused)))
		Expect(db.WaitRemoved(ctx, []cesium.ChannelKey{idx})).To(SatisfyAll(
			MatchError(errRemoveRefused),
			beMarked(cesium.ErrRemoveFailed),
		))
		Expect(fs.Exists(dirOf(idx))).To(BeTrue())
		fs.prefix.Store(nil)
		Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
		Expect(db.WaitRemoved(ctx, keys)).To(Succeed())
		Eventually(func() (bool, error) { return fs.Exists(dirOf(idx)) }).
			Should(BeFalse())
	})

	It("Should end a wait for the index that began before the removal of its data "+
		"channel failed", func(ctx SpecContext) {
		var (
			disk    = Intercept(xfs.NewMem())
			reports = make(chan error)
			db      = mustOpenDBOnFS(ctx, disk, cesium.WithErrorHandler(
				func(err error) { reports <- err },
			))
			began, refuse = make(chan struct{}), make(chan struct{})
		)
		Expect(write(ctx, db, telem.SecondTS, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(1, 2),
				telem.NewSeriesV[int64](1, 2),
			},
		), chs...)).To(Succeed())
		disk.Add(func(c *Call) bool {
			return c.Op == OpRemove && strings.HasPrefix(c.Path, dirOf(data)+"/")
		}, func(*Call, func() error) error {
			close(began)
			<-refuse
			return errRemoveRefused
		})
		Expect(db.Delete([]cesium.ChannelKey{idx, data})).To(Succeed())
		Eventually(began).Should(BeClosed())
		waited := make(chan error, 1)
		go func() { waited <- db.WaitRemoved(ctx, []cesium.ChannelKey{idx}) }()
		Consistently(waited).ShouldNot(Receive())
		close(refuse)
		// The pass has not yet recorded that the index waits for the data channel.
		Consistently(waited).ShouldNot(Receive())
		Eventually(reports).Should(Receive(MatchError(errRemoveRefused)))
		Eventually(waited).Should(Receive(beMarked(cesium.ErrRemoveFailed)))
	})

	Context("While a channel names a deleted index", func() {
		BeforeEach(func() {
			Expect(db.Delete([]cesium.ChannelKey{idx})).To(Succeed())
		})

		It("Should wait until Run removes the files of the index", func(
			ctx SpecContext,
		) {
			waited := wait(ctx, idx)
			Consistently(waited, 50*time.Millisecond).ShouldNot(Receive())
			Expect(fs.Exists(dirOf(idx))).To(BeTrue())
			Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
			Eventually(waited).Should(Receive(BeNil()))
			Eventually(func() (bool, error) { return fs.Exists(dirOf(idx)) }).
				Should(BeFalse())
		})

		It("Should return a removal of the index that fails during the wait", func(
			ctx SpecContext,
		) {
			waited := wait(ctx, idx)
			Consistently(waited, 50*time.Millisecond).ShouldNot(Receive())
			dir := dirOf(idx)
			fs.prefix.Store(&dir)
			Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
			Eventually(waited).Should(Receive(SatisfyAll(
				MatchError(errRemoveRefused),
				beMarked(cesium.ErrRemoveFailed),
			)))
			Eventually(errs).Should(Receive(MatchError(errRemoveRefused)))
		})

		It("Should return an error when Run returns before the removal", func(
			ctx SpecContext,
		) {
			waited := wait(ctx, idx)
			Consistently(waited, 50*time.Millisecond).ShouldNot(Receive())
			stop()
			Eventually(waited).Should(Receive(MatchError(ContainSubstring(
				"run returned before the removal",
			))))
		})

		It("Should return the error of ctx when it ends", func(ctx SpecContext) {
			waitCtx, cancel := context.WithCancel(ctx)
			waited := wait(waitCtx, idx)
			Consistently(waited, 50*time.Millisecond).ShouldNot(Receive())
			cancel()
			Eventually(waited).Should(Receive(MatchError(context.Canceled)))
		})
	})
})
