// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read_test

import (
	"context"
	"math/rand/v2"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/recovery"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
)

var _ = Describe("Records", func() {
	const (
		key  channel.Key = 5
		gone channel.Key = 6
	)
	var (
		fs xfs.FS
		e  *store.Engine
		at telem.TimeStamp
	)
	// segmentOf returns sealed segment id of key, of length bytes, with one sample at
	// stamp.
	segmentOf := func(id uint64, stamp telem.TimeStamp, length uint32) state.Segment {
		return state.Segment{
			ID:       id,
			Clock:    key,
			Version:  segment.RawVersion,
			DataType: uint8(telem.CodeOf(telem.TimestampT)),
			Sealed:   true,
			Length:   length,
			Pointers: state.NewPointers(state.Pointer{
				First:     stamp,
				Last:      stamp,
				Alignment: telem.NewAlignment(uint32(id), 0),
				Length:    8,
				Samples:   1,
			}),
		}
	}
	// Segments 1 and 2 go to a part at the first switch. Segment 3 holds enough dead
	// bytes for a rewrite, so no part takes it.
	BeforeEach(func() {
		fs, at = xfs.NewMem(), telem.Now()
		// The channel file of the old layout makes the open take the snapshot.
		dir := MustSucceed(fs.Sub(names.Dir(key)))
		file := MustSucceed(dir.Open(meta.File, os.O_CREATE|os.O_WRONLY))
		Expect(file.Close()).To(Succeed())
		e, _ = MustSucceed2(store.OpenEngine(
			&store.EngineConfig{
				RootConfig: recovery.RootConfig{
					FS:               fs,
					Clock:            xtime.Real,
					Random:           rand.NewPCG(1, 2),
					Executor:         func(f func()) { go f() },
					IdentityStore:    func(uint64) error { return nil },
					LogFileSize:      log.MinFileSizeAt(log.MinDeleteReserve),
					LogDeleteReserve: log.MinDeleteReserve,
					Threshold:        0.2,
				},
				ErrorHandler: func(error) {},
				ClearHandler: func(error) {},
				PartSize:     1,
			},
			func(uint64, int) (*state.Snapshot, []store.UnreadFile, error) {
				return &state.Snapshot{
					Limits: state.Limits{Segments: 4, Alignments: 4},
					Channels: []*state.Channel{state.NewChannel(
						key,
						segmentOf(1, at, 8),
						segmentOf(2, at+10, 8),
						segmentOf(3, at+20, 1<<20),
					)},
				}, nil, nil
			},
		))
		StartRun(func(ctx context.Context) error {
			return e.Run(ctx, store.Background{
				Segment:       func(channel.Key, state.Segment) {},
				Start:         func(context.Context) func() { return func() {} },
				RemoveDeleted: func(context.Context) {},
			})
		})
		Eventually(func() uint64 { return e.LoadChannel(key).Oldest }).
			Should(BeNumerically(">", 0))
		count := e.Register()
		DeferCleanup(func() { e.Unregister(count) })
	})

	Describe("SegmentReaching", func() {
		It("Should return a segment that a part holds", func() {
			seg := MustBeOK(MustSucceed2(read.SegmentReaching(e, key, 1, at, at)))
			Expect(seg.ID).To(BeEquivalentTo(1))
			Expect(seg.Part).ToNot(BeZero())
			Expect(seg.Pointers.Size()).To(Equal(8 * telem.Byte))
		})

		It("Should return a segment that no part holds", func() {
			seg := MustBeOK(MustSucceed2(
				read.SegmentReaching(e, key, 3, at+20, at+20),
			))
			Expect(seg.ID).To(BeEquivalentTo(3))
			Expect(seg.Part).To(BeZero())
		})

		DescribeTable("Should find none",
			func(k channel.Key, id uint64, offset telem.TimeStamp) {
				seg, ok := MustSucceed2(
					read.SegmentReaching(e, k, id, at+offset, at+offset),
				)
				Expect(ok).To(BeFalse())
				Expect(seg).To(BeZero())
			},
			Entry("for an id that no segment of the time has", key, uint64(9),
				telem.TimeStamp(0)),
			Entry("for a segment of a part at another time", key, uint64(2),
				telem.TimeStamp(0)),
			Entry("for a key that the state does not hold", gone, uint64(1),
				telem.TimeStamp(0)),
		)

		It("Should return the error of a part that it cannot read", func() {
			part := checkpoint.PartName(e.LoadChannel(key).Oldest)
			Expect(fs.Remove(part)).To(Succeed())
			Expect(read.SegmentReaching(e, key, 1, at, at)).Error().
				To(MatchError(checkpoint.ErrPartReadFailed))
		})
	})
})
