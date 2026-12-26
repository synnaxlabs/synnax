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
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: an undo after an earlier undo with a higher identity", func() {
	// identity returns the identity of a database that opens with the random source
	// PCG(seed, 2).
	identity := func(seed uint64) uint64 {
		r := rand.New(rand.NewPCG(seed, 2))
		id := r.Uint64()
		for id == 0 {
			id = r.Uint64()
		}
		return id
	}
	higher := uint64(2)
	for identity(higher) <= identity(1) {
		higher++
	}
	own := fmt.Sprintf(".%016x.undone", identity(1))
	next := fmt.Sprintf(".%016x.undone", identity(1)+1)
	type undo struct {
		start telem.TimeStamp
		head  string
		seed  uint64
	}
	// build makes the old layout, then for each earlier undo converts with the identity
	// of seed, commits until head, and restores. It then converts once more for the
	// last undo, and returns fs, the backup, and the files of the earlier undos.
	build := func(
		ctx SpecContext,
		earlier []undo,
		last undo,
	) (xfs.FS, xfs.FS, map[string][]byte) {
		GinkgoHelper()
		root := xfs.NewMem()
		fs, backup := MustSucceed(root.Sub("db")), MustSucceed(root.Sub("backup"))
		writeOldSamples(fs)
		backUpMeta(fs, backup)
		convert := func(u undo) {
			GinkgoHelper()
			putBack := takeOldMeta(fs)
			// The smallest log switches, and writes the next head, after the fewest
			// commits.
			db := openDBOnFS(
				ctx,
				fs,
				cesium.WithRandom(rand.NewPCG(u.seed, 2)),
				cesium.WithLogDeleteReserve(log.MinDeleteReserve),
				cesium.WithLogFileSize(
					telem.Size(log.MinFileSizeAt(log.MinDeleteReserve)),
				),
			)
			stop := StartRun(db.Run)
			keys := []cesium.ChannelKey{metaIndexCh.Key, metaDataCh.Key}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    metaIndexCh.Key,
				Start:    u.start * telem.SecondTS,
				Types:    testutil.Types(metaIndexCh, metaDataCh),
			}))
			nextLog := awaitNextLog(fs, 1)
			for i := 0; i == 0 || !MustSucceed(fs.Exists(u.head)); i++ {
				Expect(i).To(BeNumerically("<", 1_000_000))
				at := u.start + telem.TimeStamp(i*3)
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(at, at+1, at+2),
					telem.NewSeriesV(1.0, 2.0, 3.0),
				}), nil))
				MustSucceed2(w.Commit(ctx, nil))
				// A Commit does not log, so the loop syncs each time the writer asks.
				select {
				case <-w.SyncDue():
					Expect(w.Sync(ctx)).To(Succeed())
				default:
				}
				if switchedTo(fs, nextLog) {
					nextLog = awaitNextLog(fs, nextLog)
				}
			}
			Expect(w.Close(ctx)).To(Succeed())
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			putBack()
		}
		for _, u := range earlier {
			convert(u)
			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
		}
		first := undoneIn(fs)
		convert(last)
		return fs, backup, first
	}
	newest := func(fs xfs.FS) string {
		GinkgoHelper()
		var heads []string
		for _, info := range MustSucceed(fs.List("")) {
			if strings.HasSuffix(info.Name(), ".head") {
				heads = append(heads, info.Name())
			}
		}
		slices.Sort(heads)
		return heads[len(heads)-1]
	}
	// expectSuffix expects each file of the earlier undos to keep its bytes, every
	// other
	// undone file to have the suffix want, and the old layout to open.
	expectSuffix := func(
		ctx SpecContext,
		fs xfs.FS,
		first map[string][]byte,
		want string,
	) {
		GinkgoHelper()
		expectFiles(fs, first)
		last := lo.OmitByKeys(undoneIn(fs), lo.Keys(first))
		Expect(last).ToNot(BeEmpty())
		for file := range last {
			Expect(file).To(HaveSuffix(want))
		}
		expectOldSamples(ctx, fs)
	}
	// crashAt returns the rename that a crash cuts short: the first, the second, the
	// first in the root, the newest head, or the first of the second channel.
	type crashAt func(fs xfs.FS) func(from string, n int) bool
	var (
		firstRename crashAt = func(xfs.FS) func(string, int) bool {
			return func(_ string, n int) bool { return n == 0 }
		}
		secondRename crashAt = func(xfs.FS) func(string, int) bool {
			return func(_ string, n int) bool { return n == 1 }
		}
		firstRoot crashAt = func(xfs.FS) func(string, int) bool {
			return func(from string, _ int) bool { return !strings.Contains(from, "/") }
		}
		newestHead crashAt = func(fs xfs.FS) func(string, int) bool {
			head := newest(fs)
			return func(from string, _ int) bool { return from == head }
		}
		secondChannel crashAt = func(xfs.FS) func(string, int) bool {
			return func(from string, _ int) bool { return strings.HasPrefix(from, "2/") }
		}
	)
	for _, st := range []struct {
		name    string
		earlier []undo
		want    string
	}{
		{
			name:    "an unrelated earlier undo with a higher identity",
			earlier: []undo{{10, "0000000000000001.head", higher}},
			want:    own,
		},
		{
			name:    "an earlier undo of the same identity",
			earlier: []undo{{10, "0000000000000001.head", 1}},
			want:    next,
		},
		{
			name: "an earlier undo of the same identity, then an unrelated higher one",
			earlier: []undo{
				{10, "0000000000000001.head", 1},
				{50_000, "0000000000000002.head", higher},
			},
			want: next,
		},
		{
			name: "an unrelated higher undo, then an earlier undo of the same identity",
			earlier: []undo{
				{10, "0000000000000001.head", higher},
				{50_000, "0000000000000002.head", 1},
			},
			want: next,
		},
	} {
		last := undo{100_000, fmt.Sprintf("%016x.head", len(st.earlier)+1), 1}
		Context(st.name, func() {
			It("Should take one suffix", func(ctx SpecContext) {
				fs, backup, first := build(ctx, st.earlier, last)
				Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
				expectSuffix(ctx, fs, first, st.want)
			})

			DescribeTable(
				"Should take the same suffix again after a crash in the renames",
				func(ctx SpecContext, at crashAt) {
					fs, backup, first := build(ctx, st.earlier, last)
					errCrash := errors.New("crash")
					crash, n := at(fs), 0
					disk := Intercept(fs)
					var rule *Rule
					rule = disk.Add(func(c *Call) bool {
						return c.Op == OpRename &&
							layoutFile.MatchString(c.Path)
					}, func(c *Call, next func() error) error {
						if crash(c.Path, n) {
							rule.Stop()
							return errCrash
						}
						n++
						return next()
					})
					Expect(cesium.RestoreMeta(disk, backup, "orphans")).
						To(MatchError(errCrash))
					Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
					expectSuffix(ctx, fs, first, st.want)
				},
				Entry("at the first rename", firstRename),
				Entry("at the second rename", secondRename),
				Entry("at the first file of the root", firstRoot),
				Entry("at the newest head", newestHead),
				Entry("at the first file of the second channel", secondChannel),
			)

			// A power loss can keep a later rename in a directory and lose an earlier
			// one.
			It("Should take the same suffix after a power loss keeps only a later "+
				"rename", func(ctx SpecContext) {
				fs, backup, first := build(ctx, st.earlier, last)
				var segments []string
				for _, info := range MustSucceed(fs.List("1")) {
					if strings.HasSuffix(info.Name(), ".seg") {
						segments = append(segments, "1/"+info.Name())
					}
				}
				slices.Sort(segments)
				Expect(segments).ToNot(BeEmpty())
				kept := segments[len(segments)-1]
				Expect(fs.Rename(kept, kept+st.want)).To(Succeed())
				Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
				expectSuffix(ctx, fs, first, st.want)
			})
		})
	}
})

// awaitNextLog waits until fs holds the whole file of the log after live, which the
// database makes in the background, and returns its generation. Without that file the
// live log cannot switch, and refuses a commit once it is full.
func awaitNextLog(fs xfs.FS, live uint64) uint64 {
	GinkgoHelper()
	size := MustSucceed(fs.Stat(log.Name(live))).Size()
	Eventually(func() (int64, error) {
		info, err := fs.Stat(log.Name(live + 1))
		if err != nil {
			return 0, err
		}
		return info.Size(), nil
	}).Should(Equal(size))
	return live + 1
}

// switchedTo reports whether the log of generation is live: its file is all zeros until
// the switch writes its header.
func switchedTo(fs xfs.FS, generation uint64) bool {
	GinkgoHelper()
	f := MustSucceed(fs.Open(log.Name(generation), os.O_RDONLY))
	defer func() { Expect(f.Close()).To(Succeed()) }()
	header := make([]byte, log.HeaderSize)
	MustSucceed(f.ReadAt(header, 0))
	return MustBeOK(log.HeaderDB(header)) != 0
}
