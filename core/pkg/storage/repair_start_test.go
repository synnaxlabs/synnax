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
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// The first head and log of a database, and those that its first repair writes over
// log 2, which a switch prepared and never used.
const (
	firstHead    = "0000000000000001.head"
	firstLog     = "0000000000000001.log"
	repairedHead = "0000000000000002.head"
	repairedLog  = "0000000000000002.log"
)

// flipFS flips a byte near the start of the file called name in each read of it, while
// on returns true.
type flipFS struct {
	xfs.FS
	name string
	on   func() bool
}

func (f flipFS) Sub(dir string) (xfs.FS, error) {
	sub, err := f.FS.Sub(dir)
	return flipFS{FS: sub, name: f.name, on: f.on}, err
}

func (f flipFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || path.Base(name) != f.name {
		return file, err
	}
	return flipFile{File: file, on: f.on}, nil
}

type flipFile struct {
	xfs.File
	on func() bool
}

func (f flipFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(p, off)
	if at := 24 - off; f.on() && at >= 0 && at < int64(n) {
		p[at] ^= 0xFF
	}
	return n, err
}

// repaired matches the warning of a repair whose report report matches.
func repaired(report types.GomegaMatcher) types.GomegaMatcher {
	return WithTransform(func(err error) *cesium.Report {
		if r, ok := errors.AsType[storage.RepairedError](err); ok {
			return &r.Report
		}
		return nil
	}, And(Not(BeNil()), HaveValue(report)))
}

// opensFS counts the opens of each file by its name.
type opensFS struct {
	xfs.FS
	*opens
}

type opens struct {
	mu    sync.Mutex
	count map[string]int
}

func newOpensFS() opensFS {
	return opensFS{FS: xfs.Default, opens: &opens{count: make(map[string]int)}}
}

func (f opensFS) Sub(dir string) (xfs.FS, error) {
	sub, err := f.FS.Sub(dir)
	return opensFS{FS: sub, opens: f.opens}, err
}

func (f opensFS) Open(name string, flag int) (xfs.File, error) {
	f.mu.Lock()
	f.count[path.Base(name)]++
	f.mu.Unlock()
	return f.FS.Open(name, flag)
}

var _ = Describe("A start on damaged time-series files", func() {
	var (
		dir  string
		h    *handled
		logs *observer.ObservedLogs
		cfg  storage.LayerConfig
	)
	seconds := func(s ...telem.TimeStamp) []telem.TimeStamp {
		for i := range s {
			s[i] *= telem.SecondTS
		}
		return s
	}
	BeforeEach(func(ctx SpecContext) {
		dir, h = GinkgoT().TempDir(), &handled{}
		var ins alamos.Instrumentation
		ins, logs = ObservedInstrumentation(zapcore.WarnLevel)
		cfg = PointerLog(dir).Override(storage.LayerConfig{
			Instrumentation: ins,
			ErrorHandler:    h.handle,
		})
		WriteSynced(ctx, dir, []telem.TimeStamp{1, 2}, []telem.TimeStamp{3, 4},
			[]telem.TimeStamp{5})
	})
	// start opens the data, commits its update when commit is true, and returns the
	// stamps that it holds.
	start := func(ctx context.Context, commit bool) ([]telem.TimeStamp, error) {
		GinkgoHelper()
		l, err := storage.OpenLayer(ctx, cfg)
		if err != nil {
			return nil, err
		}
		if commit && l.Update != nil {
			Expect(l.Update.Commit()).To(Succeed())
		}
		stop := GoRun(ctx, l.Run)
		fr, err := l.TS.Read(ctx, telem.TimeRangeMax, IndexKey)
		var out []telem.TimeStamp
		for _, s := range fr.Get(IndexKey).Series {
			for i := range int(s.Len()) {
				out = append(out, telem.TimeStamp(
					MustSucceed(telem.ValueAs[int64](s, i)),
				))
			}
		}
		return out, errors.Join(err, stop(), l.Close(ctx))
	}
	// record makes the metadata store hold id as the database identity, or none when
	// id is 0.
	record := func(ctx context.Context, id uint64) {
		GinkgoHelper()
		l := MustSucceed(storage.OpenLayer(ctx, PointerLog(dir)))
		if id == 0 {
			Expect(l.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
		} else {
			Expect(l.KV.Set(
				ctx,
				[]byte("cesium.identity"),
				binary.LittleEndian.AppendUint64(nil, id),
			)).To(Succeed())
		}
		Expect(l.Close(ctx)).To(Succeed())
	}
	files := func() map[string]string {
		GinkgoHelper()
		return treeOf(filepath.Join(dir, "cesium"))
	}
	// damaged returns the names of the damaged logs that a repair set aside.
	damaged := func() []string {
		GinkgoHelper()
		var out []string
		for name := range files() {
			if strings.Contains(name, ".damaged") {
				out = append(out, name)
			}
		}
		return out
	}
	listed := func() []observer.LoggedEntry {
		return logs.FilterMessage("found this damage in the time-series files").All()
	}

	It("Should open whole files as Cesium alone does, and report nothing", func(
		ctx SpecContext,
	) {
		l := MustSucceed(storage.OpenLayer(ctx, cfg))
		id := MustSucceed(storedIdentity(l))
		Expect(l.Close(ctx)).To(Succeed())
		same := filepath.Join(GinkgoT().TempDir(), "cesium")
		Expect(os.CopyFS(same, os.DirFS(filepath.Join(dir, "cesium")))).To(Succeed())
		alone, opened := newOpensFS(), newOpensFS()
		Expect(MustSucceed(cesium.Open(
			ctx,
			same,
			cesium.WithFS(alone),
			cesium.WithIdentity(id),
		)).Close(ctx)).To(Succeed())
		cfg.TSFS = opened
		Expect(MustSucceed(storage.OpenLayer(ctx, cfg)).Close(ctx)).To(Succeed())
		Expect(alone.count).To(HaveKey(firstLog))
		for name, count := range alone.count {
			Expect(opened.count).To(HaveKeyWithValue(name, count))
		}
		Expect(h.all()).To(BeEmpty())
		Expect(logs.Len()).To(BeZero())
	})

	It("Should repair a bad frame, open with every sample, and warn once", func(
		ctx SpecContext,
	) {
		BreakCommit(dir, 3*telem.SecondTS)
		Expect(start(ctx, false)).To(Equal(seconds(1, 2, 3, 4, 5)))
		Expect(h.all()).To(ConsistOf(And(
			MatchError("repaired damaged time-series files, and wrote storage log 2"),
			repaired(And(
				HaveField("Repaired", BeTrue()),
				HaveField("Generation", Equal(uint64(2))),
				HaveField("BadFrames", HaveLen(1)),
				HaveField("Rebuilt", ConsistOf(HaveField("Samples", Equal(int64(2))))),
			)),
		)))
		Expect(logs.FilterMessageSnippet("which can take a while").Len()).To(Equal(1))

		By("Repairing and reporting nothing at the next start")
		*h = handled{}
		Expect(start(ctx, false)).To(Equal(seconds(1, 2, 3, 4, 5)))
		Expect(h.all()).To(BeEmpty())
		Expect(listed()).To(HaveLen(1))
	})

	It("Should repair a root whose only head fails its checks, and open with every "+
		"sample", func(ctx SpecContext) {
		head := filepath.Join(dir, "cesium", firstHead)
		b := MustSucceed(xfs.ReadFile(xfs.Default, head))
		b[24] ^= 0xFF
		writeFile(head, string(b))
		Expect(start(ctx, false)).To(Equal(seconds(1, 2, 3, 4, 5)))
		Expect(h.all()).To(ConsistOf(repaired(And(
			HaveField("Repaired", BeTrue()),
			HaveField("BadFiles", ContainElement(HaveField("File", firstHead))),
		))))
		Expect(damaged()).To(ContainElement(firstHead + ".damaged"))
	})

	It("Should fail with the damage and the cause when the repair fails, rename no "+
		"file, and hold the list in the log", func(ctx SpecContext) {
		BreakCommit(dir, 3*telem.SecondTS)
		before := files()
		cfg.TSFS = fstestutil.WrapFaultyFS(
			xfs.Default,
			fstestutil.WithFailOpen(repairedHead),
		)
		Expect(start(ctx, false)).Error().To(And(
			markedBy(cesium.ErrCorrupt),
			markedBy(fstestutil.ErrFault),
			MatchError(ContainSubstring("after a bad frame")),
			MatchError(ContainSubstring("failed to repair the time-series files")),
		))
		// The repair writes over log 2, which no head names, before it fails.
		after := files()
		Expect(slices.Sorted(maps.Keys(after))).
			To(Equal(slices.Sorted(maps.Keys(before))))
		delete(after, repairedLog)
		delete(before, repairedLog)
		Expect(after).To(Equal(before))
		Expect(h.all()).To(BeEmpty())
		Expect(listed()).To(ConsistOf(HaveField("ContextMap()", HaveKeyWithValue(
			"report",
			And(
				HaveField("BadFrames", HaveLen(1)),
				HaveField("Rebuilt", HaveLen(1)),
				HaveField("Repaired", BeFalse()),
			),
		))))
	})

	It("Should open, and report the error, when the repair cannot rename a damaged log",
		func(ctx SpecContext) {
			BreakCommit(dir, 3*telem.SecondTS)
			cfg.TSFS = fstestutil.WrapFaultyFS(
				xfs.Default,
				fstestutil.WithFailRename(firstLog),
			)
			Expect(start(ctx, false)).To(Equal(seconds(1, 2, 3, 4, 5)))
			Expect(h.all()).To(ConsistOf(
				repaired(HaveField("Repaired", BeTrue())),
				markedBy(fstestutil.ErrFault),
			))
		})

	It("Should fail after one repair when the repaired files are damaged too", func(
		ctx SpecContext,
	) {
		BreakCommit(dir, 3*telem.SecondTS)
		cfg.TSFS = flipFS{
			FS:   xfs.Default,
			name: repairedHead,
			on:   func() bool { return true },
		}
		Expect(start(ctx, false)).Error().To(markedBy(cesium.ErrCorrupt))
		Expect(h.all()).To(ConsistOf(repaired(HaveField("Repaired", BeTrue()))))
		Expect(damaged()).To(ConsistOf(firstLog + ".damaged"))
	})

	It("Should open, and report nothing, when the damage was a read fault that passed",
		func(ctx SpecContext) {
			before := files()
			cfg.TSFS = flipFS{FS: xfs.Default, name: firstHead, on: func() bool {
				return logs.Len() == 0
			}}
			Expect(start(ctx, false)).To(Equal(seconds(1, 2, 3, 4, 5)))
			Expect(logs.Len()).To(Equal(1))
			Expect(h.all()).To(BeEmpty())
			for name := range before {
				Expect(files()).To(HaveKey(name))
			}
		})

	It("Should refuse the files of another database, and repair nothing", func(
		ctx SpecContext,
	) {
		record(ctx, 0)
		BreakCommit(dir, 3*telem.SecondTS)
		before := files()
		Expect(start(ctx, false)).Error().To(And(
			markedBy(cesium.ErrIdentity),
			MatchError(ContainSubstring("synnax repair --adopt")),
		))
		Expect(files()).To(Equal(before))
		Expect(h.all()).To(BeEmpty())
	})

	It("Should refuse the damage when updates are disabled, and change no file", func(
		ctx SpecContext,
	) {
		BreakCommit(dir, 3*telem.SecondTS)
		before := files()
		cfg.UpdateDisabled = new(true)
		Expect(start(ctx, false)).Error().To(And(
			markedBy(cesium.ErrCorrupt),
			MatchError(ContainSubstring("Run `synnax repair`")),
		))
		Expect(files()).To(Equal(before))
		Expect(h.all()).To(BeEmpty())
	})

	It("Should refuse files whose heads and logs are lost, name the ways on, and "+
		"change no file", func(ctx SpecContext) {
		for name := range files() {
			if ext := path.Ext(name); ext == ".head" || ext == ".log" {
				Expect(os.Remove(filepath.Join(dir, "cesium", name))).To(Succeed())
			}
		}
		before := files()
		Expect(start(ctx, false)).Error().To(And(
			markedBy(cesium.ErrHeadsLost),
			MatchError(ContainSubstring("run `synnax repair`")),
		))
		Expect(files()).To(Equal(before))
		Expect(h.all()).To(BeEmpty())
	})

	It("Should repair a root whose heads are lost and whose log stays, and open with "+
		"every sample", func(ctx SpecContext) {
		for name := range files() {
			if path.Ext(name) == ".head" {
				Expect(os.Remove(filepath.Join(dir, "cesium", name))).To(Succeed())
			}
		}
		Expect(start(ctx, false)).To(Equal(seconds(1, 2, 3, 4, 5)))
		Expect(h.all()).To(ConsistOf(repaired(HaveField("Repaired", BeTrue()))))
	})

	Describe("with a log record that breaks a rule", func() {
		refuse := func() {
			GinkgoHelper()
			cesiumtestutil.AppendRefusedSeal(
				MustSucceed(xfs.Default.Sub(filepath.Join(dir, "cesium"))),
			)
		}

		DescribeTable("Should refuse the start, name the command, and change no file",
			func(ctx SpecContext, readFault bool) {
				refuse()
				if readFault {
					cfg.TSFS = flipFS{
						FS:   xfs.Default,
						name: firstHead,
						on: func() bool {
							return logs.Len() == 0
						},
					}
				}
				before := files()
				Expect(start(ctx, false)).Error().To(And(
					markedBy(cesium.ErrRecordRefused),
					MatchError(ContainSubstring("Run `synnax repair`")),
				))
				Expect(files()).To(Equal(before))
				Expect(h.all()).To(BeEmpty())
			},
			Entry("at once", false),
			Entry("after a read fault of the head that passed", true),
		)

		It("Should skip and report the record when no head passes its checks", func(
			ctx SpecContext,
		) {
			refuse()
			head := filepath.Join(dir, "cesium", firstHead)
			b := MustSucceed(xfs.ReadFile(xfs.Default, head))
			b[24] ^= 0xFF
			writeFile(head, string(b))
			Expect(start(ctx, false)).To(Equal(seconds(1, 2, 3, 4, 5)))
			Expect(h.all()).To(ConsistOf(repaired(HaveField(
				"Skipped",
				HaveExactElements(HaveField("Kind", "Seal")),
			))))
		})

		It("Should fail an update without the command, and open after a repair", func(
			ctx SpecContext,
		) {
			cfg.Version = "0.63.0"
			MustSucceed(start(ctx, true))
			refuse()
			before := files()
			cfg.Version = "0.64.0"
			Expect(start(ctx, false)).Error().To(And(
				MatchError(HavePrefix("Update to Core 0.64.0 failed")),
				Not(MatchError(ContainSubstring("synnax repair"))),
			))
			Expect(files()).To(Equal(before))
			rep := MustSucceed(storage.Repair(
				ctx,
				func(cesium.Report) bool { return true },
				cfg,
			))
			Expect(rep.Refused).To(BeTrue())
			cfg.Version = "0.63.0"
			Expect(start(ctx, false)).To(Equal(seconds(1, 2, 3, 4, 5)))
		})
	})

	Describe("inside an update", func() {
		It("Should repair the files of an update that converts nothing, and leave "+
			"files that the older version opens after an undo", func(ctx SpecContext) {
			cfg.Version = "0.63.0"
			MustSucceed(start(ctx, true))
			BreakCommit(dir, 3*telem.SecondTS)
			*h = handled{}
			cfg.Version = "0.64.0"
			l := MustSucceed(storage.OpenLayer(ctx, cfg))
			Expect(h.all()).To(ContainElement(
				repaired(HaveField("Repaired", BeTrue())),
			))
			Expect(l.Close(ctx)).To(Succeed())
			Expect(l.Update.Undo(ctx, errors.New("crashed"))).
				To(MatchError(HavePrefix("Update to Core 0.64.0 failed: crashed.")))

			*h = handled{}
			cfg.Version = "0.63.0"
			Expect(start(ctx, false)).To(Equal(seconds(1, 2, 3, 4, 5)))
			Expect(h.all()).ToNot(ContainElement(repaired(Not(BeZero()))))
		})

		It("Should refuse files whose heads and logs are lost, and leave each file in "+
			"place after the undo, so a repair then lets the update run", func(
			ctx SpecContext,
		) {
			cfg.Version = "0.63.0"
			MustSucceed(start(ctx, true))
			for name := range files() {
				if ext := path.Ext(name); ext == ".head" || ext == ".log" {
					Expect(os.Remove(filepath.Join(dir, "cesium", name))).To(Succeed())
				}
			}
			before := files()
			cfg.Version = "0.64.0"
			Expect(start(ctx, false)).Error().To(And(
				MatchError(HavePrefix("Update to Core 0.64.0 failed")),
				MatchError(ContainSubstring("run `synnax repair`")),
			))
			Expect(files()).To(Equal(before))
			rep := MustSucceed(storage.Repair(
				ctx,
				func(cesium.Report) bool { return true },
				cfg,
			))
			Expect(rep.Unrecovered).ToNot(BeEmpty())
			cfg.Version = "0.63.0"
			l := MustSucceed(storage.OpenLayer(ctx, cfg))
			Expect(l.Close(ctx)).To(Succeed())
			Expect(newBackups(dir).Retry()).To(Equal("0.64.0"))
			cfg.Version = "0.64.0"
			l = MustSucceed(storage.OpenLayer(ctx, cfg))
			Expect(l.Update.Commit()).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
		})

		It("Should repair files whose database the metadata store records, and move "+
			"nothing aside, when the directory records no version", func(
			ctx SpecContext,
		) {
			BreakCommit(dir, 3*telem.SecondTS)
			cfg.Version = "0.63.0"
			Expect(start(ctx, true)).To(Equal(seconds(1, 2, 3, 4, 5)))
			Expect(h.all()).To(ContainElement(
				repaired(HaveField("Repaired", BeTrue())),
			))
			Expect(undoneIn(xfs.Default, dir)).To(BeEmpty())
		})

		It(
			"Should refuse the files of a database other than the one that the metadata "+
				"store records, when the directory records no version",
			func(
				ctx SpecContext,
			) {
				record(ctx, 7)
				BreakCommit(dir, 3*telem.SecondTS)
				cfg.Version = "0.63.0"
				Expect(start(ctx, true)).Error().
					To(MatchError(ContainSubstring("synnax repair --adopt")))
				Expect(h.all()).To(BeEmpty())
				Expect(damaged()).To(BeEmpty())
			},
		)

		It("Should convert again over the damaged files of an earlier conversion, and "+
			"move them aside with no repair", func(ctx SpecContext) {
			dir = newDataDir()
			createOld(ctx, dir, "0.62.0")
			writeOld(dir, 1, indexCh.Key, dataCh.Key)
			l, closeLayer := MustSucceed2(openOnLog(
				ctx,
				storage.LayerConfig{
					Dirname:     dir,
					Version:     "0.63.0",
					LogFileSize: LogFileSize,
				},
			))
			Expect(l.TS.Identity().Converted).To(BeTrue())
			before := MustSucceed(samplesOf(ctx, l))
			// The undo of an older Core restores a metadata store with no identity and
			// leaves the files of the pointer log.
			Expect(l.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
			Expect(closeLayer()).To(Succeed())
			writeFile(filepath.Join(dir, "VERSION"), "0.62.1")
			head := filepath.Join(dir, "cesium", firstHead)
			b := MustSucceed(xfs.ReadFile(xfs.Default, head))
			b[24] ^= 0xFF
			writeFile(head, string(b))

			l, closeLayer = MustSucceed2(openOnLog(ctx, storage.LayerConfig{
				Dirname:      dir,
				Version:      "0.63.0",
				ErrorHandler: h.handle,
				LogFileSize:  LogFileSize,
			}))
			Expect(l.TS.Identity().Converted).To(BeTrue())
			Expect(samplesOf(ctx, l)).To(Equal(before))
			Expect(closeLayer()).To(Succeed())
			Expect(h.all()).To(ConsistOf(
				markedBy(storage.ErrMovedAside),
				markedBy(storage.ErrConverted),
			))
			Expect(undoneIn(xfs.Default, dir)).To(ContainElement(
				HavePrefix(firstHead),
			))
			Expect(damaged()).To(BeEmpty())
		})

		Context("When every head and log of an earlier conversion is lost", func() {
			var before map[cesium.ChannelKey][]byte
			// lose converts the old files of a new data directory, undoes the update as
			// an older Core does, and removes every head and log of the conversion. The
			// metadata store keeps the identity of the conversion when held is true.
			lose := func(ctx context.Context, held bool) {
				GinkgoHelper()
				dir = newDataDir()
				createOld(ctx, dir, "0.62.0")
				writeOld(dir, 1, indexCh.Key, dataCh.Key)
				l, closeLayer := MustSucceed2(openOnLog(
					ctx,
					storage.LayerConfig{
						Dirname:     dir,
						Version:     "0.63.0",
						LogFileSize: LogFileSize,
					},
				))
				before = MustSucceed(samplesOf(ctx, l))
				if !held {
					Expect(l.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
				}
				Expect(closeLayer()).To(Succeed())
				writeFile(filepath.Join(dir, "VERSION"), "0.62.1")
				for name := range files() {
					if ext := path.Ext(name); ext == ".head" || ext == ".log" {
						Expect(os.Remove(filepath.Join(dir, "cesium", name))).
							To(Succeed())
					}
				}
			}

			It("Should convert again when the metadata store holds no identity, and "+
				"move the files of the conversion aside", func(ctx SpecContext) {
				lose(ctx, false)
				l, closeLayer := MustSucceed2(openOnLog(ctx, storage.LayerConfig{
					Dirname:      dir,
					Version:      "0.63.0",
					ErrorHandler: h.handle,
					LogFileSize:  LogFileSize,
				}))
				Expect(l.TS.Identity().Converted).To(BeTrue())
				Expect(samplesOf(ctx, l)).To(Equal(before))
				Expect(closeLayer()).To(Succeed())
				Expect(h.all()).To(ConsistOf(
					markedBy(storage.ErrMovedAside),
					markedBy(storage.ErrConverted),
				))
				Expect(files()).To(HaveKey(MatchRegexp(`^[0-9]+/.+\.undone$`)))
				Expect(damaged()).To(BeEmpty())
			})

			It("Should refuse the start when the metadata store holds the identity of "+
				"the conversion, and remove no file", func(ctx SpecContext) {
				lose(ctx, true)
				lost := files()
				Expect(openOnLog(ctx, storage.LayerConfig{
					Dirname:      dir,
					Version:      "0.63.0",
					ErrorHandler: h.handle,
					LogFileSize:  LogFileSize,
				})).Error().To(And(
					MatchError(HavePrefix("Update to Core 0.63.0 failed")),
					MatchError(ContainSubstring("run `synnax repair`")),
				))
				// The undo of the update sets aside the files of the conversion.
				after := files()
				for name := range lost {
					Expect(after).To(Or(HaveKey(name), HaveKey(HavePrefix(name+"."))))
				}
				Expect(h.all()).To(BeEmpty())
			})
		})
	})

	It("Should refuse files whose heads and logs are lost when no update converts, "+
		"even when the metadata store holds no identity", func(ctx SpecContext) {
		record(ctx, 0)
		for name := range files() {
			if ext := path.Ext(name); ext == ".head" || ext == ".log" {
				Expect(os.Remove(filepath.Join(dir, "cesium", name))).To(Succeed())
			}
		}
		lost := files()
		Expect(start(ctx, false)).Error().To(And(
			markedBy(cesium.ErrHeadsLost),
			MatchError(ContainSubstring("run `synnax repair`")),
		))
		Expect(files()).To(Equal(lost))
		Expect(h.all()).To(BeEmpty())
	})

	It("Should open with the same samples after a power loss at each sync of the "+
		"repair", func(ctx SpecContext) {
		BreakCommit(dir, 3*telem.SecondTS)
		base := MustSucceed(fault.New(fault.Config{}))
		for name, data := range treeOf(dir) {
			Expect(xfs.WriteFile(
				MustSucceed(base.Sub(path.Join(diskDir, path.Dir(name)))),
				path.Base(name),
				[]byte(data),
			)).To(Succeed())
		}
		base.Writeback()
		// open opens the time-series files of disk with the metadata store of base, so
		// each fault is in the time-series files.
		open := func(disk *fault.FS) error {
			GinkgoHelper()
			c := diskConfig(MustSucceed(base.Crash(fault.CrashConfig{})), "0.0.0")
			c.TSFS = disk
			l, err := storage.OpenLayer(ctx, c)
			if err != nil {
				return err
			}
			stop := GoRun(ctx, l.Run)
			Expect(l.TS.Read(ctx, telem.TimeRangeMax, IndexKey)).
				To(HaveField("Len()", Equal(int64(5))))
			return errors.Join(stop(), l.Close(ctx))
		}
		repairs, failed := 0, 0
		for at := uint64(1); at <= 12; at++ {
			disk := MustSucceed(base.Crash(fault.CrashConfig{}))
			Expect(disk.Arm(fault.Config{SyncErrorAt: at})).To(Succeed())
			if open(disk) != nil {
				failed++
			}
			for _, crash := range crashes {
				image := MustSucceed(disk.Crash(crash))
				if !MustSucceed(image.Exists(
					path.Join(diskDir, "cesium", repairedHead),
				)) {
					repairs++
				}
				Expect(open(image)).To(Succeed())
			}
		}
		Expect(failed).To(BeNumerically(">", 2))
		Expect(repairs).To(BeNumerically(">", 2))
	})
})
