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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("One clock handoff check", func() {
	var (
		db   *testDB
		data cesium.ChannelKey
		keys []cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, FileSystems["memFS"]())
		data = db.createStored(ctx, telem.Int64T)
		keys = []cesium.ChannelKey{data}
	})
	stored := func(ctx SpecContext, tr telem.TimeRange) []int64 {
		GinkgoHelper()
		return db.values(ctx, tr, data)
	}

	DescribeTable(
		"Should give a channel back from its last commit after a stream-only writer "+
			"held it",
		func(ctx SpecContext, giveBack func(*storageWriter) error) {
			a := db.mustOpenWriter(ctx, storageConfig{
				ControlSubject: control.Subject{Key: "a", Name: "a"},
				Channels:       keys,
				Start:          10 * telem.SecondTS,
				Authorities:    []control.Authority{100},
			})
			MustSucceed(a.Write(ctx, a.frame(keys, 10, 11, 12)))
			MustSucceed(a.Commit(ctx))
			b := MustSucceed(db.OpenWriter(ctx, storageConfig{
				ControlSubject: control.Subject{Key: "b", Name: "b"},
				Channels:       keys,
				Start:          20 * telem.SecondTS,
				Mode:           writer.ModeStreamOnly,
				Authorities:    []control.Authority{200},
			}))
			Expect(giveBack(b)).To(Succeed())
			MustSucceed(a.Write(ctx, a.frame(keys, 13, 14)))
			MustSucceed(a.Commit(ctx))
			Expect(stored(ctx, telem.TimeRangeMax)).
				To(Equal([]int64{10, 11, 12, 13, 14}))
			Expect(stored(ctx, telem.TimeRange{
				Start: 13 * telem.SecondTS,
				End:   15 * telem.SecondTS,
			})).To(Equal([]int64{13, 14}))
		},
		Entry("close", func(b *storageWriter) error { return b.Close() }),
		Entry("set authority", func(b *storageWriter) error {
			DeferCleanup(func() { Expect(b.Close()).To(Succeed()) })
			return b.SetAuthority(storageConfig{
				ControlSubject: testSubject,
				Channels:       keys,
				Authorities:    []control.Authority{0},
			})
		}),
	)

	DescribeTable(
		"Should commit the samples of the holder that a handoff took a channel from, "+
			"once the channel comes back",
		func(ctx SpecContext, giveBack func(*storageWriter) error) {
			a := db.mustOpenWriter(ctx, storageConfig{
				ControlSubject: control.Subject{Key: "a", Name: "a"},
				Channels:       keys,
				Start:          10 * telem.SecondTS,
				Authorities:    []control.Authority{100},
			})
			MustSucceed(a.Write(ctx, a.frame(keys, 10, 11)))
			b := MustSucceed(db.OpenWriter(ctx, storageConfig{
				ControlSubject: control.Subject{Key: "b", Name: "b"},
				Channels:       keys,
				Start:          20 * telem.SecondTS,
				Authorities:    []control.Authority{200},
			}))
			Expect(giveBack(b)).To(Succeed())
			Expect(MustSucceed(a.Commit(ctx))).To(Equal(11*telem.SecondTS + 1))
			Expect(stored(ctx, telem.TimeRangeMax)).To(Equal([]int64{10, 11}))
		},
		Entry("close", func(b *storageWriter) error { return b.Close() }),
		Entry("set authority", func(b *storageWriter) error {
			DeferCleanup(func() { Expect(b.Close()).To(Succeed()) })
			return b.SetAuthority(storageConfig{
				ControlSubject: testSubject,
				Channels:       keys,
				Authorities:    []control.Authority{0},
			})
		}),
	)
})
