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
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	pebblev1 "github.com/cockroachdb/pebble"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/kv/pebblekv/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// openOnLog opens a Layer of cfg with Cesium on the pointer log, commits the update
// that the open starts, and runs the Layer. The returned close stops the run and closes
// the Layer.
func openOnLog(
	ctx context.Context,
	cfg storage.LayerConfig,
) (*storage.Layer, func() error, error) {
	l, err := storage.OpenLayer(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	if l.Update != nil {
		if err = l.Update.Commit(); err != nil {
			return nil, nil, errors.Join(err, l.Close(ctx))
		}
	}
	stop := GoRun(ctx, l.Run)
	return l, func() error { return errors.Join(stop(), l.Close(ctx)) }, nil
}

// storedIdentity returns the Cesium identity that the key-value store of l holds.
func storedIdentity(l *storage.Layer) (uint64, error) {
	b, closer, err := l.KV.Get([]byte("cesium.identity"))
	if err != nil {
		return 0, err
	}
	if len(b) != 8 {
		return 0, errors.Join(errors.Newf("%d bytes", len(b)), closer.Close())
	}
	return binary.LittleEndian.Uint64(b), closer.Close()
}

// samplesOf returns the bytes of indexCh and dataCh that a read of l returns.
func samplesOf(
	ctx context.Context,
	l *storage.Layer,
) (map[cesium.ChannelKey][]byte, error) {
	fr, err := l.TS.Read(ctx, telem.TimeRangeMax, indexCh.Key, dataCh.Key)
	if err != nil {
		return nil, err
	}
	data := make(map[cesium.ChannelKey][]byte)
	for _, key := range []cesium.ChannelKey{indexCh.Key, dataCh.Key} {
		for _, s := range fr.Get(key).Series {
			data[key] = append(data[key], s.Data...)
		}
	}
	return data, nil
}

// undoneIn returns the names in the Cesium directory of fs, under dir, that an undo
// moved aside.
func undoneIn(fs xfs.FS, dir string) ([]string, error) {
	infos, err := fs.List(filepath.Join(dir, "cesium"))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, info := range infos {
		if strings.HasSuffix(info.Name(), ".undone") {
			names = append(names, info.Name())
		}
	}
	return names, nil
}

// markedBy matches an error that ref marks.
func markedBy(ref error) types.GomegaMatcher {
	return MatchError(func(err error) bool { return errors.Is(err, ref) }, ref.Error())
}

// handled collects the errors that a Layer sends to its error handler.
type handled struct {
	mu   sync.Mutex
	errs []error
}

func (h *handled) handle(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.errs = append(h.errs, err)
}

func (h *handled) all() []error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]error(nil), h.errs...)
}

// unsteadyFS gives a file whose reads at the path name never agree: each read of it
// flips its bytes by another mask. The name uses "/" as the separator on every OS.
type unsteadyFS struct {
	xfs.FS
	name string
}

func (f unsteadyFS) Sub(dir string) (xfs.FS, error) {
	sub, err := f.FS.Sub(dir)
	if err != nil {
		return nil, err
	}
	// The storage layer joins its OS path with the Cesium directory, so dir holds "\"
	// on Windows.
	dir = path.Clean(filepath.ToSlash(dir))
	if dir == "." {
		return unsteadyFS{FS: sub, name: f.name}, nil
	}
	name, ok := strings.CutPrefix(f.name, dir+"/")
	if !ok {
		return sub, nil
	}
	return unsteadyFS{FS: sub, name: name}, nil
}

func (f unsteadyFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || name != f.name {
		return file, err
	}
	return &unsteadyFile{File: file}, nil
}

type unsteadyFile struct {
	xfs.File
	reads byte
}

func (f *unsteadyFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(p, off)
	f.reads++
	for i := range p[:n] {
		p[i] ^= f.reads
	}
	return n, err
}

// errHeadStopped is the error of headStopFS.
var errHeadStopped = errors.New("stopped once head 1 exists")

// headStopFS fails each open of log 1 once head 1 exists, as a start that stops after
// Cesium commits head 1 and before its open returns. When early is true, it fails each
// open of log 1, as a start that stops before Cesium stores the identity.
type headStopFS struct {
	xfs.FS
	early bool
}

func (f headStopFS) Sub(dir string) (xfs.FS, error) {
	sub, err := f.FS.Sub(dir)
	if err != nil {
		return nil, err
	}
	return headStopFS{FS: sub, early: f.early}, nil
}

func (f headStopFS) Open(name string, flag int) (xfs.File, error) {
	if name == "0000000000000001.log" {
		headed, err := f.Exists("0000000000000001.head")
		if err != nil || headed || f.early {
			return nil, errors.Join(errHeadStopped, err)
		}
	}
	return f.FS.Open(name, flag)
}

var _ = Describe("Cesium identity", func() {
	It("Should store the identity of a new database and open with it", func(
		ctx SpecContext,
	) {
		dir := newDataDir()
		cfg := storage.LayerConfig{
			Dirname:     dir,
			Version:     "0.63.0",
			LogFileSize: LogFileSize,
		}
		l, closeLayer := MustSucceed2(openOnLog(ctx, cfg))
		id := l.TS.Identity().DB
		Expect(id).ToNot(BeZero())
		Expect(storedIdentity(l)).To(Equal(id))
		write(ctx, l, 1, indexCh.Key, dataCh.Key)
		written := MustSucceed(samplesOf(ctx, l))
		Expect(closeLayer()).To(Succeed())

		l, closeLayer = MustSucceed2(openOnLog(ctx, cfg))
		Expect(l.TS.Identity()).To(Equal(cesium.Identity{DB: id}))
		Expect(samplesOf(ctx, l)).To(Equal(written))
		Expect(closeLayer()).To(Succeed())
		Expect(undoneIn(xfs.Default, dir)).To(BeEmpty())
	})

	It("Should convert the old layout again after an undo of the update, and store "+
		"the new identity", func(ctx SpecContext) {
		dir := newDataDir()
		createOld(ctx, dir, "0.62.0")
		writeOld(dir, 1, indexCh.Key, dataCh.Key)
		before := oldSamples(1)
		cfg := storage.LayerConfig{
			Dirname:     dir,
			Version:     "0.63.0",
			LogFileSize: LogFileSize,
		}
		l, closeLayer := MustSucceed2(openOnLog(ctx, cfg))
		id := l.TS.Identity()
		Expect(id.Converted).To(BeTrue())
		write(ctx, l, 100, indexCh.Key, dataCh.Key)
		Expect(closeLayer()).To(Succeed())

		Expect(newBackups(dir).LosesTelemetry(onlyBackup(dir))).To(BeTrue())
		Expect(newBackups(dir).LosesTelemetry("0000000001-0.10.0")).To(BeFalse())
		Expect(MustSucceed(newBackups(dir).Undo()).Backup.Version).To(Equal("0.62.0"))
		l, closeLayer = MustSucceed2(openOnLog(ctx, cfg))
		again := l.TS.Identity()
		Expect(again.Converted).To(BeTrue())
		Expect(again.DB).ToNot(Equal(id.DB))
		Expect(storedIdentity(l)).To(Equal(again.DB))
		Expect(samplesOf(ctx, l)).To(Equal(before))
		Expect(closeLayer()).To(Succeed())
		Expect(undoneIn(xfs.Default, dir)).To(ContainElement(
			fmt.Sprintf("0000000000000001.head.%016x.undone", id.DB),
		))
	})

	It("Should lose no telemetry in the undo of an update that did not commit", func(
		ctx SpecContext,
	) {
		dir := newDataDir()
		createOld(ctx, dir, "0.62.0")
		writeOld(dir, 1, indexCh.Key, dataCh.Key)
		_, closeLayer := MustSucceed2(openOnLog(
			ctx,
			storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.63.0",
				LogFileSize: LogFileSize,
			},
		))
		Expect(closeLayer()).To(Succeed())
		name, marker := onlyBackup(dir), filepath.Join(dir, updateMarkerFile)
		loses := func() bool {
			GinkgoHelper()
			return MustSucceed(newBackups(dir).LosesTelemetry(name))
		}
		Expect(marker).ToNot(BeAnExistingFile())
		Expect(loses()).To(BeTrue())
		writeFile(marker, name+"\n0.63.0")
		Expect(loses()).To(BeFalse())

		By("Finding the loss when the marker names another backup, or does not read")
		writeFile(marker, "0000000001-0.10.0\n0.63.0")
		Expect(loses()).To(BeTrue())
		Expect(os.Remove(marker)).To(Succeed())
		Expect(os.Mkdir(marker, 0o750)).To(Succeed())
		Expect(loses()).To(BeTrue())
	})

	It("Should remove the files of an uncommitted conversion when the metadata store "+
		"of the backup is in the oldest format", func(ctx SpecContext) {
		dir := newDataDir()
		Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
		old := MustSucceed(pebblev1.Open(filepath.Join(dir, "kv"), &pebblev1.Options{
			FormatMajorVersion: pebblev1.FormatMostCompatible,
			Logger:             NewNoopLogger(),
		}))
		Expect(old.Close()).To(Succeed())
		l, closeLayer := MustSucceed2(openOnLog(
			ctx,
			storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.63.0",
				LogFileSize: LogFileSize,
			},
		))
		write(ctx, l, 1, indexCh.Key, dataCh.Key)
		Expect(closeLayer()).To(Succeed())
		name := onlyBackup(dir)
		writeFile(filepath.Join(dir, updateMarkerFile), name+"\n0.63.0")
		MustSucceed(newBackups(dir).Restore(name))
		Expect(undoneIn(xfs.Default, dir)).To(BeEmpty())
		Expect(entries(filepath.Join(dir, "cesium"))).
			ToNot(ContainElement(HaveSuffix(".head")))
	})

	It("Should back up no Cesium file of the pointer log, and keep every Cesium file "+
		"at the undo", func(ctx SpecContext) {
		dir := newDataDir()
		l, closeLayer := MustSucceed2(openOnLog(
			ctx,
			storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.63.0",
				LogFileSize: LogFileSize,
			},
		))
		id := l.TS.Identity().DB
		write(ctx, l, 1, indexCh.Key, dataCh.Key)
		Expect(closeLayer()).To(Succeed())
		l, closeLayer = MustSucceed2(openOnLog(
			ctx,
			storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.64.0",
				LogFileSize: LogFileSize,
			},
		))
		write(ctx, l, 100, indexCh.Key, dataCh.Key)
		written := MustSucceed(samplesOf(ctx, l))
		Expect(closeLayer()).To(Succeed())
		Expect(archiveEntries(archiveFile(dir, onlyBackup(dir)))).
			To(HaveEach(HavePrefix("kv/")))
		files := entries(filepath.Join(dir, "cesium"))

		Expect(newBackups(dir).LosesTelemetry(onlyBackup(dir))).To(BeFalse())
		Expect(MustSucceed(newBackups(dir).Undo()).OrphanedDir).To(BeEmpty())
		Expect(entries(filepath.Join(dir, "cesium"))).To(Equal(files))
		l, closeLayer = MustSucceed2(openOnLog(
			ctx,
			storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.63.0",
				LogFileSize: LogFileSize,
			},
		))
		Expect(l.TS.Identity()).To(Equal(cesium.Identity{DB: id}))
		Expect(samplesOf(ctx, l)).To(Equal(written))
		Expect(closeLayer()).To(Succeed())
	})

	It("Should report the conversion, and each old file it left unread, to the error "+
		"handler", func(ctx SpecContext) {
		dir := newDataDir()
		createOld(ctx, dir, "0.62.0")
		writeOld(dir, 1, indexCh.Key, dataCh.Key)
		var h handled
		l, closeLayer := MustSucceed2(openOnLog(ctx, storage.LayerConfig{
			Dirname:      dir,
			Version:      "0.63.0",
			ErrorHandler: h.handle,
			TSFS: unsteadyFS{
				FS:   xfs.Default,
				name: path.Join(filepath.ToSlash(dir), "cesium", "1", "1.domain"),
			},
			LogFileSize: LogFileSize,
		}))
		Expect(l.TS.Identity().Unread).To(HaveLen(1))
		Expect(closeLayer()).To(Succeed())
		Expect(h.all()).To(ContainElements(
			markedBy(storage.ErrConverted),
			And(
				markedBy(storage.ErrUnread),
				MatchError(HavePrefix("the conversion left these files unread: "+
					"1/1.domain (channel 1, from ")),
			),
		))
	})

	It("Should report each channel directory that the conversion skipped, with the "+
		"reason, to the error handler", func(ctx SpecContext) {
		dir := newDataDir()
		createOld(ctx, dir, "0.62.0")
		writeOld(dir, 1, indexCh.Key, dataCh.Key)
		Expect(os.Remove(filepath.Join(dir, "cesium", "1", "meta.json"))).To(Succeed())
		var h handled
		_, closeLayer := MustSucceed2(openOnLog(ctx, storage.LayerConfig{
			Dirname:      dir,
			Version:      "0.63.0",
			ErrorHandler: h.handle,
			LogFileSize:  LogFileSize,
		}))
		Expect(closeLayer()).To(Succeed())
		Expect(h.all()).To(ContainElement(And(
			markedBy(storage.ErrUnread),
			MatchError("the conversion left these files unread: the directory 1 "+
				"(channel 1, skipped: no meta.json); the directory 2 (channel 2, "+
				"skipped: its index, channel 1, does not convert)"),
		)))
	})

	It("Should open after an update with no backup that stopped once the conversion "+
		"committed its head", func(ctx SpecContext) {
		dir := newDataDir()
		createOld(ctx, dir, "0.62.0")
		writeOld(dir, 1, indexCh.Key, dataCh.Key)
		before := oldSamples(1)
		cfg := storage.LayerConfig{
			Dirname:              dir,
			Version:              "0.63.0",
			UpdateBackupDisabled: new(true),
			LogFileSize:          LogFileSize,
		}
		stopped := cfg
		stopped.TSFS = headStopFS{FS: xfs.Default}
		Expect(openOnLog(ctx, stopped)).Error().To(MatchError(errHeadStopped))
		l, closeLayer := MustSucceed2(openOnLog(ctx, cfg))
		Expect(storedIdentity(l)).To(Equal(l.TS.Identity().DB))
		Expect(samplesOf(ctx, l)).To(Equal(before))
		Expect(closeLayer()).To(Succeed())
	})

	It("Should report at each start that the next undo loses telemetry, and nothing "+
		"once a later update backs up the new layout", func(ctx SpecContext) {
		dir := newDataDir()
		createOld(ctx, dir, "0.62.0")
		writeOld(dir, 1, indexCh.Key, dataCh.Key)
		start := func(v string) []error {
			GinkgoHelper()
			var h handled
			_, closeLayer := MustSucceed2(openOnLog(ctx, storage.LayerConfig{
				Dirname:      dir,
				Version:      v,
				ErrorHandler: h.handle,
				LogFileSize:  LogFileSize,
			}))
			Expect(closeLayer()).To(Succeed())
			return h.all()
		}
		Expect(start("0.63.0")).To(ConsistOf(markedBy(storage.ErrConverted)))
		Expect(start("0.63.0")).To(ConsistOf(markedBy(storage.ErrConverted)))
		Expect(start("0.64.0")).To(BeEmpty())
		Expect(start("0.64.0")).To(BeEmpty())
	})

	It("Should report at each start the files that an undo moved aside, until they "+
		"are gone", func(ctx SpecContext) {
		dir := newDataDir()
		createOld(ctx, dir, "0.62.0")
		writeOld(dir, 1, indexCh.Key, dataCh.Key)
		cfg := storage.LayerConfig{
			Dirname:     dir,
			Version:     "0.63.0",
			LogFileSize: LogFileSize,
		}
		l, closeLayer := MustSucceed2(openOnLog(ctx, cfg))
		suffix := fmt.Sprintf(".%016x.undone", l.TS.Identity().DB)
		Expect(closeLayer()).To(Succeed())
		Expect(MustSucceed(newBackups(dir).Undo()).Backup.Version).To(Equal("0.62.0"))
		start := func() []error {
			GinkgoHelper()
			var h handled
			cfg.ErrorHandler = h.handle
			_, closeLayer := MustSucceed2(openOnLog(ctx, cfg))
			Expect(closeLayer()).To(Succeed())
			return h.all()
		}
		movedAside := And(
			markedBy(storage.ErrMovedAside),
			MatchError(
				"the names of the files that an undo moved aside end with "+suffix,
			),
		)
		Expect(start()).To(ConsistOf(movedAside, markedBy(storage.ErrConverted)))
		Expect(start()).To(ConsistOf(movedAside, markedBy(storage.ErrConverted)))
		root := MustSucceed(os.OpenRoot(filepath.Join(dir, "cesium")))
		Expect(fs.WalkDir(
			root.FS(),
			".",
			func(name string, _ fs.DirEntry, err error) error {
				if err != nil || !strings.HasSuffix(name, suffix) {
					return err
				}
				return root.Remove(name)
			},
		)).To(Succeed())
		Expect(root.Close()).To(Succeed())
		Expect(start()).To(ConsistOf(markedBy(storage.ErrConverted)))
	})

	It("Should move aside the files of an earlier conversion that an undo by an older "+
		"Core left, and convert again, inside an update that converts",
		func(ctx SpecContext) {
			dir := newDataDir()
			createOld(ctx, dir, "0.62.0")
			writeOld(dir, 1, indexCh.Key, dataCh.Key)
			before := oldSamples(1)
			l, closeLayer := MustSucceed2(openOnLog(
				ctx,
				storage.LayerConfig{
					Dirname:     dir,
					Version:     "0.63.0",
					LogFileSize: LogFileSize,
				},
			))
			first := l.TS.Identity().DB
			write(ctx, l, 100, indexCh.Key, dataCh.Key)
			// The undo of an older Core restores a metadata store with no identity and
			// leaves the files of the pointer log.
			Expect(l.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
			Expect(closeLayer()).To(Succeed())
			writeFile(filepath.Join(dir, "VERSION"), "0.62.1")

			var h handled
			l, closeLayer = MustSucceed2(openOnLog(ctx, storage.LayerConfig{
				Dirname:      dir,
				Version:      "0.63.0",
				ErrorHandler: h.handle,
				LogFileSize:  LogFileSize,
			}))
			again := l.TS.Identity()
			Expect(again.Converted).To(BeTrue())
			Expect(again.DB).ToNot(Equal(first))
			Expect(storedIdentity(l)).To(Equal(again.DB))
			Expect(samplesOf(ctx, l)).To(Equal(before))
			Expect(closeLayer()).To(Succeed())
			Expect(h.all()).To(ConsistOf(
				And(
					markedBy(storage.ErrMovedAside),
					MatchError(ContainSubstring(fmt.Sprintf(".%016x.undone", first))),
				),
				markedBy(storage.ErrConverted),
			))
			Expect(undoneIn(xfs.Default, dir)).To(ContainElement(
				fmt.Sprintf("0000000000000001.head.%016x.undone", first),
			))
			// The older Core restores no backup without a Cesium directory.
			backups := MustSucceed(newBackups(dir).List())
			var second storage.Backup
			for _, b := range backups {
				if b.Version == "0.62.1" {
					second = b
				}
			}
			Expect(archiveEntries(archiveFile(dir, second.Name))).
				To(ContainElement(HavePrefix("cesium/")))
		})

	It("Should refuse a metadata store whose Cesium identity is malformed", func(
		ctx SpecContext,
	) {
		cfg := storage.LayerConfig{
			Dirname:     newDataDir(),
			Version:     "0.63.0",
			LogFileSize: LogFileSize,
		}
		l, closeLayer := MustSucceed2(openOnLog(ctx, cfg))
		Expect(l.KV.Set(ctx, []byte("cesium.identity"), []byte("cat"))).To(Succeed())
		Expect(closeLayer()).To(Succeed())
		Expect(storage.OpenLayer(ctx, cfg)).Error().
			To(MatchError(ContainSubstring("the Cesium identity has 3 bytes, not 8")))
	})

	It("Should refuse a root of another database outside an update that converts, "+
		"name both ways on, and move no file", func(ctx SpecContext) {
		dir := newDataDir()
		cfg := storage.LayerConfig{
			Dirname:     dir,
			Version:     "0.63.0",
			LogFileSize: LogFileSize,
		}
		l, closeLayer := MustSucceed2(openOnLog(ctx, cfg))
		write(ctx, l, 1, indexCh.Key, dataCh.Key)
		Expect(l.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
		Expect(closeLayer()).To(Succeed())
		files := entries(filepath.Join(dir, "cesium"))

		Expect(storage.OpenLayer(ctx, cfg)).Error().To(And(
			markedBy(cesium.ErrIdentity),
			MatchError(ContainSubstring(
				"After an undo of an update, run `synnax repair --convert`",
			)),
			MatchError(ContainSubstring("After a lost or restored metadata store, or "+
				"a start on another telemetry directory, run `synnax repair --adopt`")),
		))
		Expect(entries(filepath.Join(dir, "cesium"))).To(Equal(files))
		Expect(undoneIn(xfs.Default, dir)).To(BeEmpty())
	})
})
