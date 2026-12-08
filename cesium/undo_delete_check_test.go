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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: a delete on the old layout that keeps the files of an undo",
	func() {
		It(
			"Should keep the channels deleted after a power loss once the delete is "+
				"done",
			func(
				ctx SpecContext,
			) {
				disk := MustSucceed(fault.New(fault.Config{}))
				fs, backup := MustSucceed(disk.Sub("db")), xfs.NewMem()
				keys := []cesium.ChannelKey{metaIndexCh.Key, metaDataCh.Key}
				db := openDBOnFS(ctx, fs)
				Expect(db.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
				writeSamples(ctx, db, 1, keys...)
				Expect(db.Close()).To(Succeed())
				backUpMeta(fs, backup)
				for _, file := range MustSucceed(cesium.MetaFiles(fs)) {
					Expect(fs.Remove(file)).To(Succeed())
				}
				db = openDBOnFS(
					ctx,
					fs,
					cesium.WithPointerLog(),
					cesium.WithRandom(rand.NewPCG(1, 2)),
				)
				stop := StartRun(db.Run)
				Expect(db.CreateChannel(ctx, metaIndexCh, metaDataCh)).To(Succeed())
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    metaIndexCh.Key,
					Start:    10 * telem.SecondTS,
				}))
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(10, 11, 12),
					telem.NewSeriesV(1.0, 2.0, 3.0),
				}), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close()).To(Succeed())
				stop()
				Expect(db.Close()).To(Succeed())
				Expect(cesium.RestoreMeta(fs, backup, "orphans")).To(Succeed())
				// undone returns the names of the undone files in the directory of each
				// key.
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
				files := undone(fs)
				// A crash that keeps every change makes the setup durable, so the crash
				// below loses only what the delete did not make durable.
				disk = MustSucceed(disk.Crash(fault.CrashConfig{
					DataSurvivalRate:  1,
					EntrySurvivalRate: 1,
				}))
				fs = MustSucceed(disk.Sub("db"))
				db = openDBOnFS(ctx, fs)
				Expect(db.Delete(keys)).To(Succeed())
				for dir, names := range files {
					Eventually(func() []string { return entryNames(fs, dir) }).
						Should(ConsistOf(names))
				}
				Expect(db.Close()).To(Succeed())
				image := MustSucceed(
					MustSucceed(disk.Crash(fault.CrashConfig{})).Sub("db"),
				)
				for dir, names := range files {
					Expect(entryNames(image, dir)).To(ConsistOf(names), dir)
				}
				db = openDBOnFS(ctx, image)
				for _, key := range keys {
					Expect(db.RetrieveChannel(ctx, key)).Error().
						To(MatchError(cesium.ErrChannelNotFound))
				}
				Expect(db.Close()).To(Succeed())
			},
		)
	},
)
