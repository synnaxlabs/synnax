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
	"strings"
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
	// undone returns the names of the undone files in the directory of each key.
	undone := func(fs xfs.FS) map[string][]string {
		GinkgoHelper()
		out := map[string][]string{}
		for _, key := range keys {
			dir := channelKeyToPath(key)
			for _, name := range entryNames(fs, dir) {
				if strings.HasSuffix(name, ".undone") {
					out[dir] = append(out[dir], name)
				}
			}
			Expect(out[dir]).ToNot(BeEmpty(), dir)
		}
		return out
	}
	// convert removes the metadata files of the old layout in fs, and writes the
	// channels again on the pointer log from start seconds.
	convert := func(
		ctx SpecContext,
		fs xfs.FS,
		src rand.Source,
		start telem.TimeStamp,
	) {
		GinkgoHelper()
		for _, file := range MustSucceed(cesium.MetaFiles(fs)) {
			Expect(fs.Remove(file)).To(Succeed())
		}
		db := openDBOnFS(ctx, fs, cesium.WithPointerLog(), cesium.WithRandom(src))
		stop := StartRun(db.Run)
		Expect(db.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
		writeSamples(ctx, db, start, keys...)
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	}
	// setUp writes the channels on the old layout, converts them to the pointer log,
	// and undoes the conversion. It returns the disk, after a crash that keeps every
	// change, and the names of the undone files in the directory of each key.
	setUp := func(ctx SpecContext) (*fault.FS, map[string][]string) {
		GinkgoHelper()
		disk := MustSucceed(fault.New(fault.Config{}))
		fs, backup := MustSucceed(disk.Sub("db")), xfs.NewMem()
		db := openDBOnFS(ctx, fs)
		Expect(db.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
		writeSamples(ctx, db, 1, keys...)
		Expect(db.Close(ctx)).To(Succeed())
		backUpMeta(fs, backup)
		convert(ctx, fs, rand.NewPCG(1, 2), 10)
		Expect(cesium.RestoreMeta(ctx, fs, backup, "orphans")).To(Succeed())
		files := undone(fs)
		// A crash that keeps every change makes the setup durable, so a later crash
		// loses only what the delete did not make durable.
		disk = MustSucceed(disk.Crash(fault.CrashConfig{
			DataSurvivalRate:  1,
			EntrySurvivalRate: 1,
		}))
		return disk, files
	}

	It(
		"Should keep the channels deleted after a power loss once the delete on the "+
			"old layout is done",
		func(ctx SpecContext) {
			disk, files := setUp(ctx)
			fs := MustSucceed(disk.Sub("db"))
			db := openDBOnFS(ctx, fs)
			Expect(db.Delete(keys)).To(Succeed())
			for dir, names := range files {
				Eventually(func() []string { return entryNames(fs, dir) }).
					Should(ConsistOf(names))
			}
			Expect(db.Close(ctx)).To(Succeed())
			image := MustSucceed(MustSucceed(disk.Crash(fault.CrashConfig{})).Sub("db"))
			for dir, names := range files {
				Expect(entryNames(image, dir)).To(ConsistOf(names), dir)
			}
			db = openDBOnFS(ctx, image)
			for _, key := range keys {
				Expect(db.RetrieveChannel(ctx, key)).Error().
					To(MatchError(cesium.ErrChannelNotFound))
			}
			Expect(db.Close(ctx)).To(Succeed())
		},
	)

	It(
		"Should keep the files of an earlier undo at a delete on the pointer log, and "+
			"keep the channels deleted and free to create again after a power loss "+
			"once the delete is done",
		func(ctx SpecContext) {
			disk, files := setUp(ctx)
			fs := MustSucceed(disk.Sub("db"))
			kept := map[string][]byte{}
			for dir, names := range files {
				for _, name := range names {
					file := path.Join(dir, name)
					kept[file] = MustSucceed(xfs.ReadFile(fs, file))
				}
			}
			convert(ctx, fs, rand.NewPCG(3, 4), 20)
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
					cesium.WithPointerLog(),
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
			for file, data := range kept {
				Expect(xfs.ReadFile(image, file)).To(Equal(data), file)
			}
			db = open(image)
			for dir, names := range files {
				Expect(entryNames(image, dir)).To(ConsistOf(names), dir)
			}
			for _, key := range keys {
				Expect(db.RetrieveChannel(ctx, key)).Error().
					To(MatchError(cesium.ErrChannelNotFound))
			}
			Expect(db.Keys()).To(BeEmpty())
			stop = StartRun(db.Run)
			Expect(db.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
			writeSamples(ctx, db, 30, keys...)
			read := MustSucceed(db.Read(ctx, telem.TimeRangeMax, metaDataCh.Key))
			values := make([]float64, 0, 3)
			for _, s := range read.Get(metaDataCh.Key).Series {
				values = append(values, s.Unmarshal[float64]()...)
			}
			Expect(values).To(Equal([]float64{1, 2, 3}))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			mu.Lock()
			defer mu.Unlock()
			Expect(reported).To(BeEmpty())
		},
	)
})
