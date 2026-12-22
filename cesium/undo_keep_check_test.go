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
	"math/rand/v2"
	"os"
	"path"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// writeOldRoot writes to fs the root of the old layout that Cesium at core/v0.62.0
// wrote with three samples at 1 second to metaIndexCh and metaDataCh.
func writeOldRoot(fs xfs.FS) {
	GinkgoHelper()
	root := MustSucceed(
		xfs.Default.Sub("testutil/oldlayout/testdata/v0.62.0/three-samples"),
	)
	Expect(oldlayout.Write(fs, MustSucceed(oldlayout.Read(root))...)).To(Succeed())
}

var _ = Describe("Check: a restore that undoes the pointer log after an earlier undo "+
	"with the same identity", func() {
	It("Should keep each file of the earlier undo, and open the old layout", func(
		ctx SpecContext,
	) {
		root := xfs.NewMem()
		fs, backup := MustSucceed(root.Sub("db")), MustSucceed(root.Sub("backup"))
		writeOldRoot(fs)
		backUpMeta(fs, backup)
		// convertAndRestore moves fs to the pointer log and writes samples from start
		// seconds. It then zeroes the head and the log, so no identity passes, and
		// restores the metadata.
		convertAndRestore := func(start telem.TimeStamp) {
			GinkgoHelper()
			putBack := takeOldMeta(fs)
			db := openDBOnFS(ctx, fs, cesium.WithPointerLog())
			stop := StartRun(db.Run)
			writeSamples(ctx, db, start, metaIndexCh.Key, metaDataCh.Key)
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			putBack()
			for _, file := range []string{
				"0000000000000001.head",
				"0000000000000001.log",
			} {
				f := MustSucceed(fs.Open(file, os.O_RDWR))
				MustSucceed(f.WriteAt(make([]byte, 8192), 0))
				Expect(f.Close()).To(Succeed())
			}
			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
		}
		var undone func(dir string, into map[string][]byte)
		undone = func(dir string, into map[string][]byte) {
			GinkgoHelper()
			for _, info := range MustSucceed(fs.List(dir)) {
				name := path.Join(dir, info.Name())
				if info.IsDir() {
					undone(name, into)
				} else if strings.HasSuffix(name, ".undone") {
					into[name] = MustSucceed(xfs.ReadFile(fs, name))
				}
			}
		}
		convertAndRestore(10)
		first := map[string][]byte{}
		undone("", first)
		Expect(first).To(HaveKey(MatchRegexp(`^2/[0-9a-f]{16}\.seg\.`)))
		convertAndRestore(20)
		for name, b := range first {
			Expect(xfs.ReadFile(fs, name)).To(Equal(b), name)
		}
		db := openDBOnFS(ctx, fs)
		frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaDataCh.Key))
		Expect(frame.Len()).To(BeEquivalentTo(3))
		Expect(db.Close(ctx)).To(Succeed())
	})
})

var errUndoCrash = errors.New("crash")

// undoCrashFS fails the first rename of the file crash to an undone name, as a crash
// before that rename would.
type undoCrashFS struct {
	xfs.FS
	crash   string
	crashed *bool
}

func (f undoCrashFS) Rename(from, to string) error {
	if !*f.crashed && from == f.crash && strings.HasSuffix(to, ".undone") {
		*f.crashed = true
		return errUndoCrash
	}
	return f.FS.Rename(from, to)
}

func (f undoCrashFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return undoCrashFS{FS: sub, crash: f.crash, crashed: f.crashed}, nil
}

var _ = Describe("Check: a crash at the last rename of an undo that takes the next "+
	"identity up", func() {
	It("Should end each file of the undo under one suffix, and keep each file of the "+
		"earlier undo", func(ctx SpecContext) {
		root := xfs.NewMem()
		fs, backup := MustSucceed(root.Sub("db")), MustSucceed(root.Sub("backup"))
		writeOldRoot(fs)
		backUpMeta(fs, backup)
		// convert moves fs to the pointer log with the identity that PCG(1, 2) draws,
		// and commits samples from start seconds until the log writes head.
		convert := func(start telem.TimeStamp, head string) {
			GinkgoHelper()
			dirs := lo.Map(
				MustSucceed(cesium.MetaFiles(fs)),
				func(file string, _ int) string { return path.Dir(file) },
			)
			putBack := takeOldMeta(fs)
			db := openDBOnFS(
				ctx, fs, cesium.WithPointerLog(), cesium.WithRandom(rand.NewPCG(1, 2)),
			)
			stop := StartRun(db.Run)
			keys := []cesium.ChannelKey{metaIndexCh.Key, metaDataCh.Key}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    metaIndexCh.Key,
				Start:    start * telem.SecondTS,
				Types:    testutil.Types(metaIndexCh, metaDataCh),
			}))
			nextLog := awaitNextLog(fs, 1)
			for i := 0; !MustSucceed(fs.Exists(head)); i++ {
				Expect(i).To(BeNumerically("<", 1_000_000))
				at := start + telem.TimeStamp(i*3)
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
			// Open removes a key directory that the aside files leave with no data.
			for _, dir := range dirs {
				MustSucceed(fs.Sub(dir))
			}
			putBack()
		}
		var undone func(dir string, into map[string][]byte)
		undone = func(dir string, into map[string][]byte) {
			GinkgoHelper()
			for _, info := range MustSucceed(fs.List(dir)) {
				name := path.Join(dir, info.Name())
				if info.IsDir() {
					undone(name, into)
				} else if strings.HasSuffix(name, ".undone") {
					into[name] = MustSucceed(xfs.ReadFile(fs, name))
				}
			}
		}
		convert(10, "0000000000000001.head")
		Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
		first := map[string][]byte{}
		undone("", first)
		// The second undo has the names of the channel files of the first, so it takes
		// the next identity up. It reads the identity from the head of generation 2.
		convert(100_000, "0000000000000002.head")
		crashed := false
		Expect(cesium.RestoreMeta(
			undoCrashFS{FS: fs, crash: "0000000000000002.head", crashed: &crashed},
			backup,
			"orphans",
		)).To(MatchError(errUndoCrash))
		Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
		after := map[string][]byte{}
		undone("", after)
		bySuffix := map[string][]string{}
		for name := range after {
			if b, ok := first[name]; ok {
				Expect(after[name]).To(Equal(b), name)
				continue
			}
			suffix := name[len(name)-len(".0000000000000000.undone"):]
			bySuffix[suffix] = append(bySuffix[suffix], name)
		}
		for name := range first {
			Expect(after).To(HaveKey(name))
		}
		Expect(bySuffix).To(HaveLen(1))
		db := openDBOnFS(ctx, fs)
		frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaDataCh.Key))
		Expect(frame.Len()).To(BeEquivalentTo(3))
		Expect(db.Close(ctx)).To(Succeed())
	})
})
