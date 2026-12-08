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
	"os"
	"path"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a restore that undoes the pointer log after an earlier undo "+
	"with the same identity", func() {
	It("Should keep each file of the earlier undo, and open the old layout", func(
		ctx SpecContext,
	) {
		root := xfs.NewMem()
		fs, backup := MustSucceed(root.Sub("db")), MustSucceed(root.Sub("backup"))
		db := openDBOnFS(ctx, fs)
		Expect(db.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
		writeSamples(ctx, db, 1, metaIndexCh.Key, metaDataCh.Key)
		Expect(db.Close()).To(Succeed())
		backUpMeta(fs, backup)
		// convertAndRestore moves fs to the pointer log and writes samples from start
		// seconds. It then zeroes the head and the log, so no identity passes, and
		// restores the metadata.
		convertAndRestore := func(start telem.TimeStamp) {
			GinkgoHelper()
			for _, file := range MustSucceed(cesium.MetaFiles(fs)) {
				Expect(fs.Remove(file)).To(Succeed())
			}
			db := openDBOnFS(ctx, fs, cesium.WithPointerLog())
			stop := StartRun(db.Run)
			Expect(db.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
			writeSamples(ctx, db, start, metaIndexCh.Key, metaDataCh.Key)
			stop()
			Expect(db.Close()).To(Succeed())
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
		db = openDBOnFS(ctx, fs)
		frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaDataCh.Key))
		Expect(frame.Len()).To(BeEquivalentTo(3))
		Expect(db.Close()).To(Succeed())
	})
})
