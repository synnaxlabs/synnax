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
	"path"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a delete that keeps the files of an undo", func() {
	keys := []cesium.ChannelKey{metaIndexCh.Key, metaDataCh.Key}
	It(
		"Should keep the files of an earlier undo at a delete on the pointer log, and "+
			"keep the channels deleted and free to create again after a power loss "+
			"once the delete is done",
		func(ctx SpecContext) {
			disk := MustSucceed(fault.New(fault.Config{}))
			fs, backup := MustSucceed(disk.Sub("db")), xfs.NewMem()
			writeOldSamples(fs)
			backUpMeta(fs, backup)
			writePointerLog(ctx, fs, rand.NewPCG(1, 2), 10)
			Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
			kept := undoneIn(fs)
			Expect(kept).To(HaveKey(HavePrefix("0000000000000001.head.")))
			// files holds the names of the kept files in the directory of each key.
			files := map[string][]string{}
			for file := range kept {
				dir, name := path.Split(file)
				if dir != "" {
					files[path.Clean(dir)] = append(files[path.Clean(dir)], name)
				}
			}
			Expect(files).To(HaveLen(len(keys)))
			writePointerLog(ctx, fs, rand.NewPCG(3, 4), 20)
			// A crash that keeps every change makes the setup durable, so a later crash
			// loses only what the delete did not make durable.
			disk = MustSucceed(disk.Crash(fault.CrashConfig{
				DataSurvivalRate:  1,
				EntrySurvivalRate: 1,
			}))
			fs = MustSucceed(disk.Sub("db"))
			var (
				mu       sync.Mutex
				reported []error
			)
			open := func(fs xfs.FS) *cesium.DB {
				GinkgoHelper()
				return openDBOnFS(
					ctx,
					fs,
					cesium.WithErrorHandler(func(err error) {
						mu.Lock()
						defer mu.Unlock()
						reported = append(reported, err)
					}),
				)
			}
			db := open(fs)
			stop := StartRun(db.Run)
			Expect(db.Delete(keys)).To(Succeed())
			for dir, names := range files {
				Eventually(func() []string { return entryNames(fs, dir) }).
					Should(ConsistOf(names))
			}
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			image := MustSucceed(MustSucceed(disk.Crash(fault.CrashConfig{})).Sub("db"))
			expectBytes(image, kept)
			db = open(image)
			for dir, names := range files {
				Expect(entryNames(image, dir)).To(ConsistOf(names), dir)
			}
			for _, key := range keys {
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
				Expect(fr.Get(key).Len()).To(BeZero(), "key %d", key)
			}
			Expect(db.Keys()).To(BeEmpty())
			stop = StartRun(db.Run)
			writeSamples(ctx, db, 30, keys...)
			read := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaDataCh.Key))
			values := make([]float64, 0, 3)
			for _, s := range read.Get(metaDataCh.Key).Series {
				values = append(values, s.Unmarshal[float64]()...)
			}
			Expect(values).To(Equal([]float64{1, 2, 3}))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			expectBytes(image, kept)
			mu.Lock()
			defer mu.Unlock()
			Expect(reported).To(BeEmpty())
		},
	)
})
