// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// expectClaimAfterClose expects a delete claim on key to fail while w holds it, and to
// succeed once w closes.
func expectClaimAfterClose(db *testDB, w *writer.Writer, key cesium.ChannelKey) {
	GinkgoHelper()
	keys := channel.Keys{channel.Key(key)}
	Expect(db.svc.ClaimDelete(keys)).Error().To(SatisfyAll(
		MatchError(cesium.ErrOpen),
		MatchError(fmt.Sprintf(
			"channel <%d>: there are 1 unclosed writers/iterators accessing it: %v",
			key,
			cesium.ErrOpen,
		)),
	))
	Expect(w.Close()).To(Succeed())
	release := MustSucceed(db.svc.ClaimDelete(keys))
	release()
}

var _ = Describe("Delete claim", func() {
	var (
		db   *testDB
		key  cesium.ChannelKey
		keys channel.Keys
		cfg  writer.Config
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, fs.NewMem())
		key = GenerateChannelKey()
		Expect(db.CreateChannel(ctx, virtualChannel(key))).To(Succeed())
		keys = channel.Keys{channel.Key(key)}
		cfg = writer.Config{
			ControlSubject: testSubject,
			Keys:           keys,
			Start:          10 * telem.SecondTS,
			Sync:           new(true),
		}
	})

	// openAsync opens a writer of cfg in the background and returns the channel that
	// receives the error of the open, closing the writer when the open succeeds.
	openAsync := func(ctx context.Context) <-chan error {
		opened := make(chan error, 1)
		go func() {
			w, err := db.svc.Open(context.WithoutCancel(ctx), cfg)
			if err == nil {
				err = w.Close()
			}
			opened <- err
		}()
		return opened
	}

	It("Should refuse a claim on a leased virtual channel that a writer holds", func(
		ctx SpecContext,
	) {
		w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
		expectClaimAfterClose(db, w, key)
	})

	It("Should release the hold of a persist only writer when it closes", func(
		ctx SpecContext,
	) {
		cfg.Mode = writer.ModePersistOnly
		w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
		Expect(db.svc.ClaimDelete(keys)).Error().To(MatchError(cesium.ErrOpen))
		Expect(w.Close()).To(Succeed())
		release := MustSucceed(db.svc.ClaimDelete(keys))
		release()
	})

	It("Should open a writer once the claim it waits on releases", func(
		ctx SpecContext,
	) {
		release := MustSucceed(db.svc.ClaimDelete(keys))
		opened := openAsync(ctx)
		Consistently(opened).ShouldNot(Receive())
		release()
		Expect(receive(ctx, opened)).To(Succeed())
	})

	It("Should keep a writer waiting while an earlier claim holds after a later one "+
		"releases", func(ctx SpecContext) {
		earlier := MustSucceed(db.svc.ClaimDelete(keys))
		later := MustSucceed(db.svc.ClaimDelete(keys))
		opened := openAsync(ctx)
		later()
		Consistently(opened).ShouldNot(Receive())
		earlier()
		Expect(receive(ctx, opened)).To(Succeed())
	})

	It(
		"Should fail as not found a writer that waits out a claim whose delete "+
			"removed the channel",
		func(ctx SpecContext) {
			release := MustSucceed(db.svc.ClaimDelete(keys))
			opened := openAsync(ctx)
			Consistently(opened).ShouldNot(Receive())
			db.dropRecord(key)
			release()
			var err error
			Eventually(ctx, opened).Should(Receive(&err))
			Expect(err).To(SatisfyAll(
				MatchError(cesium.ErrChannelNotFound),
				MatchError(ContainSubstring(fmt.Sprintf("channel <%d>", key))),
			))
		},
	)

	It("Should stop waiting on a claim when the open's context ends", func(
		ctx SpecContext,
	) {
		release := MustSucceed(db.svc.ClaimDelete(keys))
		defer release()
		openCtx, cancel := context.WithCancel(ctx)
		cancel()
		Expect(db.svc.Open(openCtx, cfg)).Error().To(MatchError(context.Canceled))
	})
})

var _ = Describe("Delete claim on a stored channel", func() {
	var (
		db   *testDB
		key  cesium.ChannelKey
		keys channel.Keys
		cfg  writer.Config
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, fs.NewMem())
		key = GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
			Key:      key,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		keys = channel.Keys{channel.Key(key)}
		cfg = writer.Config{
			ControlSubject: testSubject,
			Keys:           keys,
			Start:          10 * telem.SecondTS,
			Sync:           new(true),
		}
	})

	It("Should refuse a claim on a stored channel that a writer holds", func(
		ctx SpecContext,
	) {
		w := MustSucceed(db.svc.Open(ctx, cfg))
		expectClaimAfterClose(db, w, key)
	})

	It(
		"Should fail as not found a writer that waits out a claim whose delete "+
			"removed the channel",
		func(ctx SpecContext) {
			release := MustSucceed(db.svc.ClaimDelete(keys))
			opened := make(chan error, 1)
			go func() {
				w, err := db.svc.Open(context.WithoutCancel(ctx), cfg)
				if err == nil {
					err = w.Close()
				}
				opened <- err
			}()
			Consistently(opened).ShouldNot(Receive())
			Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
			db.dropRecord(key)
			release()
			Eventually(
				ctx,
				opened,
			).Should(Receive(MatchError(cesium.ErrChannelNotFound)))
		},
	)
})
