// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage_test

import (
	"context"
	"encoding/binary"
	"maps"
	"os"
	"path/filepath"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// errRename is the error of renameFS.
var errRename = errors.New("stopped before a rename")

// renameFS fails each rename after the first left renames, as a command that stops.
type renameFS struct {
	xfs.FS
	left *int
}

func (f renameFS) Sub(dir string) (xfs.FS, error) {
	sub, err := f.FS.Sub(dir)
	return renameFS{FS: sub, left: f.left}, err
}

func (f renameFS) Rename(from, to string) error {
	if *f.left == 0 {
		return errRename
	}
	*f.left--
	return f.FS.Rename(from, to)
}

var _ = Describe("Telemetry files of another database", func() {
	var (
		dir string
		cfg storage.LayerConfig
		// first holds the samples of the old layout, and all those and the samples
		// written since the conversion.
		first, all map[cesium.ChannelKey][]byte
		// files is the identity of the database of the telemetry files.
		files uint64
	)
	yes := func() bool { return true }
	never := func() bool {
		GinkgoHelper()
		defer GinkgoRecover()
		Fail("confirm called for data that the command refuses")
		return false
	}
	// record makes the metadata store of dir record identity id, or none when id is 0.
	record := func(ctx context.Context, id uint64) {
		GinkgoHelper()
		l, closeLayer := MustSucceed2(openOnLog(ctx, cfg))
		key := []byte("cesium.identity")
		if id == 0 {
			Expect(l.KV.Delete(ctx, key)).To(Succeed())
		} else {
			Expect(l.KV.Set(ctx, key, binary.LittleEndian.AppendUint64(nil, id))).
				To(Succeed())
		}
		Expect(closeLayer()).To(Succeed())
	}
	// expectRefused checks that an open refuses the files of dir as another database.
	expectRefused := func(ctx context.Context) {
		GinkgoHelper()
		Expect(openOnLog(ctx, cfg)).Error().To(MatchError(cesium.ErrIdentity))
	}
	// reopen opens dir, and returns its samples and the identity of its database.
	reopen := func(ctx context.Context) (map[cesium.ChannelKey][]byte, cesium.Identity) {
		GinkgoHelper()
		l, closeLayer := MustSucceed2(openOnLog(ctx, cfg))
		samples := MustSucceed(samplesOf(ctx, l))
		id := l.TS.Identity()
		Expect(storedIdentity(l)).To(Equal(id.DB))
		Expect(closeLayer()).To(Succeed())
		return samples, id
	}
	// convert makes dir a directory whose update to 0.63.0 converted the old layout.
	convert := func(ctx context.Context) {
		GinkgoHelper()
		dir = newDataDir()
		cfg = storage.LayerConfig{
			Dirname:           dir,
			Version:           "0.63.0",
			PointerLogEnabled: new(true),
		}
		l := openLayer(ctx, dir, "0.62.0")
		Expect(l.TS.CreateChannel(ctx, indexCh, dataCh)).To(Succeed())
		write(ctx, l, 1, indexCh.Key, dataCh.Key)
		first = MustSucceed(samplesOf(ctx, l))
		Expect(l.Close(ctx)).To(Succeed())
		l, closeLayer := MustSucceed2(openOnLog(ctx, cfg))
		write(ctx, l, 100, indexCh.Key, dataCh.Key)
		all = MustSucceed(samplesOf(ctx, l))
		files = l.TS.Identity().DB
		Expect(closeLayer()).To(Succeed())
		Expect(all).ToNot(Equal(first))
	}
	BeforeEach(func(ctx SpecContext) { convert(ctx) })

	Describe("Adopt", func() {
		DescribeTable("Should record the database of the files, so the next open has "+
			"every sample", func(ctx SpecContext, held uint64) {
			record(ctx, held)
			expectRefused(ctx)
			Expect(storage.Adopt(ctx, yes, cfg)).To(Succeed())
			samples, id := reopen(ctx)
			Expect(samples).To(Equal(all))
			Expect(id.DB).To(Equal(files))
			Expect(id.Converted).To(BeFalse())
		},
			Entry("when the metadata store records no database", uint64(0)),
			Entry("when the metadata store records another database", uint64(7)),
		)

		It("Should change nothing when confirm refuses", func(ctx SpecContext) {
			record(ctx, 0)
			before := treeOf(dir)
			Expect(storage.Adopt(ctx, func() bool { return false }, cfg)).To(Succeed())
			Expect(treeOf(dir)).To(Equal(before))
			expectRefused(ctx)
		})

		It("Should let the update that the files failed run again after a retry, and "+
			"the older Core open the data before it", func(ctx SpecContext) {
			record(ctx, 0)
			newer := cfg
			newer.Version = "0.64.0"
			Expect(openOnLog(ctx, newer)).Error().
				To(MatchError(ContainSubstring("Update to Core 0.64.0 failed")))
			Expect(storage.Adopt(ctx, yes, newer)).To(Succeed())
			samples, _ := reopen(ctx)
			Expect(samples).To(Equal(all))
			Expect(newBackups(dir).Retry()).To(Equal("0.64.0"))
			cfg = newer
			samples, id := reopen(ctx)
			Expect(samples).To(Equal(all))
			Expect(id.DB).To(Equal(files))
		})
	})

	Describe("MoveAside", func() {
		It("Should move the files of the pointer log aside, so the next open converts "+
			"the old files again", func(ctx SpecContext) {
			record(ctx, 0)
			expectRefused(ctx)
			suffix := MustSucceed(storage.MoveAside(yes, cfg))
			Expect(undoneIn(xfs.Default, dir)).
				To(ContainElement("0000000000000001.head" + suffix))
			samples, id := reopen(ctx)
			Expect(samples).To(Equal(first))
			Expect(id.Converted).To(BeTrue())
			Expect(id.DB).ToNot(Equal(files))
		})

		It("Should change nothing when confirm refuses", func(ctx SpecContext) {
			record(ctx, 0)
			before := treeOf(dir)
			Expect(storage.MoveAside(func() bool { return false }, cfg)).To(BeEmpty())
			Expect(treeOf(dir)).To(Equal(before))
		})

		DescribeTable("Should refuse storage in memory", func(
			act func(storage.LayerConfig) error,
		) {
			Expect(act(storage.LayerConfig{InMemory: new(true)})).To(And(
				MatchError(validate.ErrValidation),
				MatchError(
					ContainSubstring("nothing to repair: the storage is in memory"),
				),
			))
		},
			Entry("Adopt", func(cfg storage.LayerConfig) error {
				return storage.Adopt(context.Background(), never, cfg)
			}),
			Entry("MoveAside", func(cfg storage.LayerConfig) error {
				_, err := storage.MoveAside(never, cfg)
				return err
			}),
		)

		It("Should refuse a directory with no files of the old layout, and change "+
			"nothing", func(ctx SpecContext) {
			dir = newDataDir()
			cfg.Dirname = dir
			l, closeLayer := MustSucceed2(openOnLog(ctx, cfg))
			Expect(l.TS.CreateChannel(ctx, indexCh, dataCh)).To(Succeed())
			write(ctx, l, 1, indexCh.Key, dataCh.Key)
			Expect(closeLayer()).To(Succeed())
			record(ctx, 0)
			before := treeOf(dir)
			Expect(storage.MoveAside(never, cfg)).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"no telemetry files of the old storage layout to convert",
				)),
			))
			Expect(treeOf(dir)).To(Equal(before))
		})

		It(
			"Should finish a move that stopped before any rename, lose no file, and let "+
				"no Adopt take a part of the files",
			func(ctx SpecContext) {
				for left, done := 0, false; !done; left++ {
					convert(ctx)
					record(ctx, 0)
					// contents returns the bytes of each file of the Cesium directory
					// by the name that it had before a move.
					contents := func() map[string]string {
						GinkgoHelper()
						named := make(map[string]string)
						for name, b := range treeOf(filepath.Join(dir, "cesium")) {
							named[undoneSuffix.ReplaceAllString(name, "")] = b
						}
						return named
					}
					before := contents()
					stopping := cfg
					stopping.TSFS = renameFS{FS: xfs.Default, left: new(left)}
					_, err := storage.MoveAside(yes, stopping)
					Expect(contents()).To(Equal(before), "left: %d", left)
					if done = err == nil; done {
						Expect(left).To(BeNumerically(">", 5))
					} else {
						Expect(err).To(MatchError(errRename))
						expectRefused(ctx)
						if left > 0 {
							tree := treeOf(dir)
							Expect(storage.Adopt(ctx, never, cfg)).To(And(
								MatchError(validate.ErrValidation),
								MatchError(ContainSubstring(
									"stopped before it moved every file aside",
								)),
							))
							Expect(treeOf(dir)).To(Equal(tree))
						}
						MustSucceed(storage.MoveAside(yes, cfg))
					}
					Expect(contents()).To(Equal(before), "left: %d", left)
					samples, _ := reopen(ctx)
					Expect(samples).To(Equal(first), "left: %d", left)
				}
			},
		)
	})

	DescribeTable("Should refuse data that has no mismatch, and change nothing", func(
		ctx SpecContext,
		act func(ctx context.Context, cfg storage.LayerConfig) error,
	) {
		expectNothing := func(cfg storage.LayerConfig, text string, marks ...error) {
			GinkgoHelper()
			before := treeOf(cfg.Dirname)
			err := act(ctx, cfg)
			Expect(err).To(MatchError(ContainSubstring(text)))
			for _, mark := range marks {
				Expect(err).To(markedBy(mark))
			}
			Expect(treeOf(cfg.Dirname)).To(Equal(before))
		}
		By("data that opens")
		expectNothing(cfg, "records the database of the telemetry files already",
			validate.ErrValidation)

		By("a version that did not update the data")
		newer := cfg
		newer.Version = "0.64.0"
		expectNothing(newer, "Core 0.64.0 has not updated the data from Core 0.63.0",
			storage.ErrRefused)

		By("a restore that did not finish")
		marker := filepath.Join(dir, "RESTORING")
		writeFile(marker, "0000000001-0.62.0")
		expectNothing(cfg, "The restore of backup 0000000001-0.62.0 did not finish",
			storage.ErrRefused)
		Expect(os.Remove(marker)).To(Succeed())

		By("an update that did not finish")
		marker = filepath.Join(dir, "UPDATING")
		writeFile(marker, "0000000001-0.62.0\n0.63.0")
		expectNothing(cfg, "An update of the data did not finish", storage.ErrRefused)
		Expect(os.Remove(marker)).To(Succeed())

		By("a Core that runs on the data")
		l, closeLayer := MustSucceed2(openOnLog(ctx, cfg))
		Expect(l).ToNot(BeNil())
		Expect(act(ctx, cfg)).
			To(MatchError(ContainSubstring("Failed to acquire lock on storage directory")))
		Expect(closeLayer()).To(Succeed())

		By("no head that passes its checks")
		record(ctx, 0)
		heads := MustSucceed(filepath.Glob(filepath.Join(dir, "cesium", "*.head")))
		Expect(heads).ToNot(BeEmpty())
		for _, head := range heads {
			Expect(os.WriteFile(head, []byte("torn"), 0o644)).To(Succeed())
		}
		expectNothing(cfg, "name no database", validate.ErrValidation)

		By("no Cesium directory")
		Expect(os.RemoveAll(filepath.Join(dir, "cesium"))).To(Succeed())
		expectNothing(cfg, "name no database", validate.ErrValidation)
		Expect(filepath.Join(dir, "cesium")).ToNot(BeADirectory())
	},
		Entry("Adopt", func(ctx context.Context, cfg storage.LayerConfig) error {
			return storage.Adopt(ctx, never, cfg)
		}),
		Entry("MoveAside", func(_ context.Context, cfg storage.LayerConfig) error {
			_, err := storage.MoveAside(never, cfg)
			return err
		}),
	)

	Describe("an older Core that wrote after an undo of the update", func() {
		// older holds the samples of the old layout, with those that the older Core
		// wrote.
		var older map[cesium.ChannelKey][]byte
		BeforeEach(func(ctx SpecContext) {
			record(ctx, 0)
			// The old layout of this Core refuses a root with files of the pointer log,
			// which an older Core does not know.
			root, hidden := filepath.Join(dir, "cesium"), GinkgoT().TempDir()
			move := func(from, to string) {
				GinkgoHelper()
				files := MustSucceed(filepath.Glob(filepath.Join(from, "*.*")))
				Expect(files).ToNot(BeEmpty())
				for _, file := range files {
					Expect(os.Rename(file, filepath.Join(to, filepath.Base(file)))).
						To(Succeed())
				}
			}
			move(root, hidden)
			version := filepath.Join(dir, "VERSION")
			writeFile(version, "0.62.0")
			l := openLayer(ctx, dir, "0.62.0")
			write(ctx, l, 50, indexCh.Key, dataCh.Key)
			older = MustSucceed(samplesOf(ctx, l))
			Expect(l.Close(ctx)).To(Succeed())
			Expect(older).ToNot(Equal(first))
			move(hidden, root)
			// A start with no backup records its version and starts no update.
			writeFile(version, "0.63.0")
			expectRefused(ctx)
		})

		It("Should keep its samples with MoveAside", func(ctx SpecContext) {
			MustSucceed(storage.MoveAside(yes, cfg))
			samples, _ := reopen(ctx)
			Expect(samples).To(Equal(older))
		})

		It("Should leave its samples out with Adopt", func(ctx SpecContext) {
			Expect(storage.Adopt(ctx, yes, cfg)).To(Succeed())
			samples, _ := reopen(ctx)
			Expect(samples).To(Equal(all))
		})
	})

	It("Should keep the names of the files of an earlier move that ended", func(
		ctx SpecContext,
	) {
		record(ctx, 0)
		earlier := MustSucceed(storage.MoveAside(yes, cfg))
		reopen(ctx)
		record(ctx, 0)
		later := MustSucceed(storage.MoveAside(yes, cfg))
		Expect(later).ToNot(Equal(earlier))
		names := slices.Collect(maps.Keys(treeOf(filepath.Join(dir, "cesium"))))
		Expect(names).To(ContainElements(
			"0000000000000001.head"+earlier,
			"0000000000000001.head"+later,
		))
		samples, _ := reopen(ctx)
		Expect(samples).To(Equal(first))
	})
})
