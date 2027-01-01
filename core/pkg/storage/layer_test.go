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
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/io/fs/testutil/pebblefs"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

type entry struct {
	Key  int32
	Name string
}

func (e entry) GorpKey() int32 { return e.Key }

// syncFailFS fails each SyncDir of dir with EIO.
type syncFailFS struct {
	xfs.FS
	dir string
}

func (f syncFailFS) SyncDir(name string) error {
	if name == f.dir {
		return syscall.EIO
	}
	return f.FS.SyncDir(name)
}

var _ = Describe("storage", func() {
	It("Should open the stores on the file systems that the config injects", func(
		ctx SpecContext,
	) {
		kvFS, tsFS := vfs.NewMem(), xfs.NewMem()
		l := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:     "data",
			Version:     "0.0.0",
			KVFS:        kvFS,
			TSFS:        tsFS,
			LogFileSize: LogFileSize,
		}))
		StartRun(l.Run)
		write(ctx, l, 1, indexCh.Key)
		Expect(kvFS.Stat(path.Join("data", "LOCK"))).Error().ToNot(HaveOccurred())
		Expect(MustSucceed(kvFS.List(path.Join("data", "kv")))).ToNot(BeEmpty())
		Expect(tsFS.Exists(path.Join("data", "cesium", "1"))).To(BeTrue())
	})

	DescribeTable("Should keep a committed write through a crash", func(
		ctx SpecContext,
		existing string,
	) {
		disk := MustSucceed(fault.New(fault.Config{}))
		if existing != "" {
			// An open that failed, or another process, made it with no sync.
			MustSucceed(disk.Sub(existing))
		}
		open := func(fs *fault.FS) *storage.Layer {
			GinkgoHelper()
			l := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
				Dirname:     path.Join("parent", "data"),
				Version:     "0.0.0",
				KVFS:        pebblefs.New(fs),
				TSFS:        fs,
				LogFileSize: LogFileSize,
			}))
			StartRun(l.Run)
			return l
		}
		Expect(open(disk).KV.Set(ctx, []byte("key"), []byte("value"))).To(Succeed())
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		Expect(image.Exists(path.Join("parent", "data", "cesium"))).To(BeTrue())
		value, closer := MustSucceed2(open(image).KV.Get([]byte("key")))
		Expect(value).To(Equal([]byte("value")))
		Expect(closer.Close()).To(Succeed())
	},
		Entry("in a new storage directory", ""),
		Entry(
			"in a storage directory that exists with no durable entry",
			path.Join("parent", "data"),
		),
		Entry(
			"in a storage directory whose parent exists with no durable entry",
			"parent",
		),
	)

	It("Should give each error that the time-series engine survives to the error "+
		"handler", func(ctx SpecContext) {
		tsFS := WrapFaultyFS(xfs.NewMem())
		errs := make(chan error, 1)
		l := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:      "data",
			Version:      "0.0.0",
			KVFS:         vfs.NewMem(),
			TSFS:         tsFS,
			ErrorHandler: func(err error) { errs <- err },
			LogFileSize:  LogFileSize,
		}))
		StartRun(l.Run)
		write(ctx, l, 1, indexCh.Key)
		tsFS.SetOptions(WithFailRemove())
		Expect(l.TS.Delete([]cesium.ChannelKey{1})).To(Succeed())
		Eventually(errs).Should(Receive(SatisfyAll(
			MatchError(ErrFault),
			MatchError(ContainSubstring(
				"failed to remove the files of a deleted channel",
			)),
		)))
		tsFS.SetOptions()
	})

	It("Should give the clear handler the marker of a failed checkpoint at the first "+
		"checkpoint", func(ctx SpecContext) {
		clock := timetestutil.NewClock(
			time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
		)
		cleared := make(chan error, 10)
		l := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:      "data",
			Version:      "0.0.0",
			KVFS:         vfs.NewMem(),
			TSFS:         xfs.NewMem(),
			Clock:        clock,
			Random:       rand.NewPCG(1, 2),
			LogFileSize:  8 << 20,
			ClearHandler: func(marker error) { cleared <- marker },
		}))
		StartRun(l.Run)
		Expect(cleared).ToNot(Receive())
		// A log switches only when it holds an entry.
		w := MustSucceed(l.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{1},
			Types: testutil.Types(
				testutil.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
			),
			Clock: 1,
			Start: 10 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.UnaryFrame(
			cesium.ChannelKey(1),
			telem.NewSeriesSecondsTSV(10),
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		Eventually(func() chan error {
			clock.Advance(25 * time.Hour)
			return cleared
		}).Should(Receive(MatchError(cesium.ErrCheckpointFailed)))
	})

	It("Should open and log a warning when a sync of the storage directory fails", func(
		ctx SpecContext,
	) {
		core, logs := observer.New(zapcore.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
			Instrumentation: alamos.New("storage", alamos.WithLogger(logger)),
			Dirname:         "data",
			Version:         "0.0.0",
			KVFS:            vfs.NewMem(),
			TSFS:            syncFailFS{FS: xfs.NewMem(), dir: "data"},
			LogFileSize:     LogFileSize,
		}))
		entries := logs.FilterMessage("failed to sync storage directory").All()
		Expect(entries).To(HaveLen(1))
		fields := entries[0].ContextMap()
		Expect(fields).To(HaveKeyWithValue("dir", "data"))
		Expect(fields).To(HaveKeyWithValue("error", syscall.EIO.Error()))
	})

	It("Should warn about a Gorp wait past GorpWaitWarning", func(ctx SpecContext) {
		core, logs := observer.New(zapcore.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		l := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
			Instrumentation: alamos.New("storage", alamos.WithLogger(logger)),
			InMemory:        new(true),
			GorpWaitWarning: 10 * time.Millisecond,
		}))
		first := l.Gorp.OpenTx()
		opened := make(chan gorp.Tx, 1)
		go func() { opened <- l.Gorp.OpenTx() }()
		Consistently(opened, 300*time.Millisecond).ShouldNot(Receive())
		Expect(first.Close()).To(Succeed())
		var second gorp.Tx
		Eventually(opened).Should(Receive(&second))
		Expect(second.Close()).To(Succeed())
		Expect(logs.FilterMessage(
			"gorp transaction waited long for the write lock",
		).Len()).To(Equal(1))
	})

	It("Should open the time-series engine on the pointer log when it is enabled", func(
		ctx SpecContext,
	) {
		tsFS := xfs.NewMem()
		l := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:     "data",
			Version:     "0.0.0",
			KVFS:        vfs.NewMem(),
			TSFS:        tsFS,
			Random:      rand.NewPCG(1, 2),
			LogFileSize: 8 << 20,
		}))
		StartRun(l.Run)()
		Expect(tsFS.Exists(
			path.Join("data", "cesium", "0000000000000001.head"),
		)).To(BeTrue())
	})

	It("Should make each log file of the pointer log the log file size of the config",
		func(ctx SpecContext) {
			tsFS := xfs.NewMem()
			l := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
				Dirname:     "data",
				Version:     "0.0.0",
				KVFS:        vfs.NewMem(),
				TSFS:        tsFS,
				Random:      rand.NewPCG(1, 2),
				LogFileSize: 8 << 20,
			}))
			StartRun(l.Run)()
			info := MustSucceed(tsFS.Stat(
				path.Join("data", "cesium", "0000000000000001.log"),
			))
			Expect(info.Size()).To(Equal(int64(8 << 20)))
		})

	DescribeTable("Should use small log files in memory",
		func(ctx SpecContext, reserve telem.Size, expected int64) {
			tsFS := xfs.NewMem()
			l := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
				InMemory:         new(true),
				TSFS:             tsFS,
				LogDeleteReserve: reserve,
			}))
			StartRun(l.Run)
			info := MustSucceed(tsFS.Stat("cesium/0000000000000001.log"))
			Expect(info.Size()).To(Equal(expected))
		},
		Entry("with the default delete reserve", telem.Size(0), int64(8<<20)),
		Entry("with a small delete reserve", telem.Size(64<<10), int64(8<<20)),
		Entry("with a large delete reserve", telem.Size(2<<20), int64(16<<20)),
	)

	It("Should keep a small WAL in memory", func(ctx SpecContext) {
		kvFS := vfs.NewMem()
		l := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
			InMemory: new(true),
			KVFS:     kvFS,
		}))
		StartRun(l.Run)
		value := make([]byte, 1<<20)
		for range 256 {
			Expect(l.KV.Set(ctx, []byte("heartbeat"), value)).To(Succeed())
		}
		var wal int64
		for _, name := range MustSucceed(kvFS.List("kv")) {
			if path.Ext(name) == ".log" {
				wal += MustSucceed(kvFS.Stat(path.Join("kv", name))).Size()
			}
		}
		Expect(wal).To(BeNumerically("<=", 32<<20))
	})

	It("Should refuse a log file size below the minimum of the pointer log", func(
		ctx SpecContext,
	) {
		Expect(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:     "data",
			Version:     "0.0.0",
			KVFS:        vfs.NewMem(),
			TSFS:        xfs.NewMem(),
			LogFileSize: 1 << 20,
		})).Error().To(MatchError(ContainSubstring("log file size 1048576")))
	})

	It("Should make each log file of the pointer log 8 times the log delete reserve "+
		"of the config", func(ctx SpecContext) {
		tsFS := xfs.NewMem()
		l := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:          "data",
			Version:          "0.0.0",
			KVFS:             vfs.NewMem(),
			TSFS:             tsFS,
			Random:           rand.NewPCG(1, 2),
			LogFileSize:      512 << 10,
			LogDeleteReserve: 64 << 10,
		}))
		StartRun(l.Run)()
		info := MustSucceed(tsFS.Stat(
			path.Join("data", "cesium", "0000000000000001.log"),
		))
		Expect(info.Size()).To(Equal(int64(512 << 10)))
	})

	It("Should refuse a log delete reserve below the minimum of the pointer log",
		func(ctx SpecContext) {
			Expect(storage.OpenLayer(ctx, storage.LayerConfig{
				Dirname:          "data",
				Version:          "0.0.0",
				KVFS:             vfs.NewMem(),
				TSFS:             xfs.NewMem(),
				LogDeleteReserve: 32 << 10,
				LogFileSize:      LogFileSize,
			})).Error().To(MatchError(ContainSubstring("log delete reserve 32768")))
		})

	It("Should refuse a negative part size", func(ctx SpecContext) {
		Expect(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:     "data",
			Version:     "0.0.0",
			KVFS:        vfs.NewMem(),
			TSFS:        xfs.NewMem(),
			PartSize:    -1,
			LogFileSize: LogFileSize,
		})).Error().To(MatchError(
			ContainSubstring("part_size: must be greater than or equal to 0"),
		))
	})

	Describe("Clock keys", func() {
		// open opens a writer of a group with no index in a layer of cfg, and returns
		// the clocks of the writer.
		open := func(
			ctx SpecContext,
			cfg storage.LayerConfig,
		) ([]cesium.ChannelKey, error) {
			GinkgoHelper()
			l := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
				InMemory:    new(true),
				LogFileSize: 8 << 20,
			}, cfg))
			StartRun(l.Run)
			l.TS.SetRecordedClocks([]cesium.ChannelKey{1})
			w, err := l.TS.OpenWriter(ctx, cesium.WriterConfig{
				Groups: []cesium.Group{{Keys: []cesium.ChannelKey{2}}},
				Types: testutil.Types(
					testutil.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
					testutil.Channel{Key: 2, Index: 1, DataType: telem.Int64T},
				),
				Start: 10 * telem.SecondTS,
			})
			if err != nil {
				return nil, err
			}
			clocks := w.Clocks()
			return clocks, w.Close(ctx)
		}

		It("Should give the time-series engine its new clock keys", func(
			ctx SpecContext,
		) {
			Expect(open(ctx, storage.LayerConfig{
				ClockKeys: func(_ context.Context, n int) ([]cesium.ChannelKey, error) {
					return slices.Repeat([]cesium.ChannelKey{77}, n), nil
				},
			})).To(Equal([]cesium.ChannelKey{77}))
		})

		It("Should return the error of the source from the open of a writer", func(
			ctx SpecContext,
		) {
			errSource := errors.New("no key left")
			Expect(open(ctx, storage.LayerConfig{
				ClockKeys: func(context.Context, int) ([]cesium.ChannelKey, error) {
					return nil, errSource
				},
			})).Error().To(MatchError(errSource))
		})

		It("Should refuse an open that needs a new clock with no source", func(
			ctx SpecContext,
		) {
			Expect(open(ctx, storage.LayerConfig{})).Error().
				To(MatchError(ContainSubstring("clock key")))
		})
	})

	It("Should check the blocks of each data read of the pointer log when read checks "+
		"are on", func(ctx SpecContext) {
		tsFS := xfs.NewMem()
		l := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:      "data",
			Version:      "0.0.0",
			KVFS:         vfs.NewMem(),
			TSFS:         tsFS,
			Random:       rand.NewPCG(1, 2),
			LogFileSize:  8 << 20,
			ReadsChecked: new(true),
		}))
		StartRun(l.Run)
		keys := []cesium.ChannelKey{1, 2}
		w := MustSucceed(l.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Types: testutil.Types(
				testutil.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: 2, Index: 1, DataType: telem.Int64T},
			),
			Clock: 1,
			Start: 10 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11, 12),
			telem.NewSeriesV[int64](1, 2, 3),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		dir := path.Join("data", "cesium", "2")
		var segs []string
		for _, e := range MustSucceed(tsFS.List(dir)) {
			if strings.HasSuffix(e.Name(), ".seg") {
				segs = append(segs, e.Name())
			}
		}
		Expect(segs).To(HaveLen(1))
		f := MustSucceed(tsFS.Open(path.Join(dir, segs[0]), os.O_RDWR))
		b := make([]byte, 1)
		MustSucceed(f.ReadAt(b, 8))
		b[0] ^= 1
		MustSucceed(f.WriteAt(b, 8))
		Expect(f.Close()).To(Succeed())
		Expect(l.TS.Read(ctx, telem.TimeRangeMax, 2)).Error().
			To(MatchError(ContainSubstring("of key 2 fails two reads")))
	})

	DescribeTable("Should compress stored telemetry in the background",
		func(ctx SpecContext, cfg storage.LayerConfig, compressed bool) {
			var (
				// Compression waits for free space.
				disk  = OnDisk(telem.Terabyte, telem.Terabyte)
				clock = timetestutil.NewClock(time.Unix(1_000_000, 0))
			)
			l := MustOpenContext(storage.OpenLayer(ctx, disk, storage.LayerConfig{
				Clock:       clock,
				Random:      rand.NewPCG(1, 2),
				LogFileSize: 8 << 20,
			}, cfg))
			StartRun(l.Run)
			keys := []cesium.ChannelKey{1, 2}
			const n = 100_000
			write := func(start telem.TimeStamp, n int) {
				GinkgoHelper()
				w := MustSucceed(l.TS.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Types: testutil.Types(
						testutil.Channel{
							Key:      1,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						testutil.Channel{Key: 2, Index: 1, DataType: telem.Int64T},
					),
					Clock: 1,
					Start: start,
				}))
				stamps := make([]telem.TimeStamp, n)
				for i := range stamps {
					stamps[i] = start.Add(telem.TimeSpan(i) * telem.Millisecond)
				}
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeries(stamps), telem.NewSeries(make([]int64, n)),
				}), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
			}
			write(telem.SecondTS, n)
			// A write a year later ends the files of the first one.
			write(telem.SecondTS.Add(365*telem.Day), 1)
			// The background work waits for its turn on the clock.
			size := func() (size int64) {
				GinkgoHelper()
				clock.Advance(time.Second)
				for _, e := range MustSucceed(
					disk.TSFS.List(path.Join(disk.Dirname, "cesium", "2")),
				) {
					size += e.Size()
				}
				return size
			}
			if compressed {
				Eventually(size).Should(BeNumerically("<", n))
			} else {
				Consistently(size).Should(BeNumerically(">", 8*n))
			}
		},
		Entry("by default", storage.LayerConfig{}, true),
		Entry("unless compression is off",
			storage.LayerConfig{CompressionDisabled: new(true)}, false),
		Entry("at no more than the background disk rate",
			storage.LayerConfig{BackgroundDiskRate: new(telem.Size(1))}, false),
	)

	Describe("Run", func() {
		It("Should run the time-series engine until its context ends", func(
			ctx SpecContext,
		) {
			l := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
				InMemory: new(true),
			}))
			StartRun(l.Run)
		})

		It("Should run the Gorp DB until its context ends", func(ctx SpecContext) {
			l := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
				InMemory: new(true),
			}))
			StartRun(l.Run)
			// A table with indexes opens only once Run runs the Gorp DB.
			MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[int32, *entry]{
				DB: l.Gorp,
				Indexes: []gorp.Index[int32, *entry]{
					gorp.NewLookupIndex(
						"name",
						func(e *entry) string { return e.Name },
					),
				},
			}))
		})

		It("Should stop the time-series engine when the Gorp DB fails", func(
			ctx SpecContext,
		) {
			l := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
				InMemory: new(true),
			}))
			StartRun(l.Gorp.Run)
			Expect(l.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
		})

		It("Should stop the Gorp DB when the time-series engine fails", func(
			ctx SpecContext,
		) {
			l := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
				InMemory: new(true),
			}))
			StartRun(l.TS.Run)
			Expect(l.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
			Expect(gorp.OpenTable(ctx, gorp.TableConfig[int32, *entry]{
				DB: l.Gorp,
				Indexes: []gorp.Index[int32, *entry]{
					gorp.NewLookupIndex(
						"name",
						func(e *entry) string { return e.Name },
					),
				},
			})).Error().To(MatchError(ContainSubstring("after DB.Run stopped")))
		})
	})

	Describe("Open", func() {
		var (
			tempDir string
			cfg     storage.LayerConfig
		)
		BeforeEach(func() {
			tempDir = MustSucceed(os.MkdirTemp("", "synnax-test"))
			// DeferCleanup runs after the layer's Close, whereas an AfterEach would
			// fire while files are still open and fail RemoveAll on Windows.
			DeferCleanup(func() { Expect(os.RemoveAll(tempDir)).To(Succeed()) })
			cfg = storage.LayerConfig{
				Dirname:     filepath.Join(tempDir, "storage"),
				Version:     "0.0.0",
				LogFileSize: LogFileSize,
			}
		})
		Describe("Acquiring a lock", func() {
			It(
				"Should return an error if the lock is already acquired",
				func(ctx SpecContext) {
					MustOpenContext(storage.OpenLayer(ctx, cfg))
					Expect(
						storage.OpenLayer(ctx, cfg),
					).Error().
						To(MatchError(ContainSubstring("Failed to acquire lock on storage directory")))
				},
			)
		})
		Describe("Permissions", func() {
			// These two tests are failing on Windows because VFS cannot create a
			// directory on Windows with custom permissions – all directories are
			// created with 777.
			if !strings.HasPrefix(runtime.GOOS, "windows") {
				Describe("Name Directory", func() {
					It(
						"Should set the correct permissions on the storage directory",
						func(ctx SpecContext) {
							cfg.Perm = xfs.UserRWX
							MustOpenContext(storage.OpenLayer(ctx, cfg))
							stat := MustSucceed(os.Stat(cfg.Dirname))
							Expect(stat.Mode().Perm()).To(Equal(cfg.Perm))
						},
					)
				})
				Describe("Existing Directory", func() {
					var p string
					BeforeEach(func() {
						p = filepath.Join(tempDir, "x-storage")
						Expect(os.Mkdir(p, xfs.UserR)).To(Succeed())
						cfg.Dirname = p
					})
					AfterEach(func() { Expect(os.RemoveAll(p)).To(Succeed()) })
					It(
						"Should return an error if the directory exists but has insufficient permissions",
						func(ctx SpecContext) {
							// use os.Stat to check the dir permissions
							cfg.Perm = xfs.UserRWX
							Expect(
								storage.OpenLayer(ctx, cfg),
							).Error().
								To(MatchError(ContainSubstring(
									"requires the storage directory to have at least",
								)))
						},
					)
				})
			}
		})
		Describe("In-Memory", func() {
			It("Should open a memory backed version of storage", func(ctx SpecContext) {
				cfg.InMemory = new(true)
				MustOpenContext(storage.OpenLayer(ctx, cfg))
			})
		})
		Describe("Aspen keys", func() {
			It(
				"Should delete only the digests and the version counter",
				func(ctx SpecContext) {
					deleted := []string{"--dig/a", "--dig/b", "ver"}
					kept := []string{"aspen.cluster", "--dig", "--dig0", "ve", "vera"}
					l := MustSucceed(storage.OpenLayer(ctx, cfg))
					for _, key := range append(deleted, kept...) {
						Expect(
							l.KV.Set(ctx, []byte(key), []byte("value")),
						).To(Succeed())
					}
					Expect(l.Close(ctx)).To(Succeed())
					l = MustOpenContext(storage.OpenLayer(ctx, cfg))
					for _, key := range deleted {
						Expect(l.KV.Get([]byte(key))).Error().
							To(MatchError(query.ErrNotFound))
					}
					for _, key := range kept {
						value, closer := MustSucceed2(l.KV.Get([]byte(key)))
						Expect(value).To(Equal([]byte("value")))
						Expect(closer.Close()).To(Succeed())
					}
				},
			)
		})
	})
	Describe("ServiceConfig", func() {
		DescribeTable("Validate", func(
			spec func(storage.LayerConfig) storage.LayerConfig,
			contains string,
		) {
			iCfg := storage.LayerConfig{
				Perm:                 xfs.UserRWX,
				InMemory:             new(false),
				UpdateBackupDisabled: new(false),
			}
			iCfg.Dirname = "foo"
			iCfg.Version = "0.60.0"
			err := spec(iCfg).Validate()
			if contains == "" {
				Expect(err).ToNot(HaveOccurred())
			} else {
				Expect(err).To(MatchError(ContainSubstring(contains)))
			}
		},
			Entry("Directory not set",
				func(cfg storage.LayerConfig) storage.LayerConfig {
					cfg.Dirname = ""
					cfg.InMemory = new(false)
					return cfg
				},
				"dirname",
			),
			Entry("Directory not set, mem-backed",
				func(cfg storage.LayerConfig) storage.LayerConfig {
					cfg.Dirname = ""
					cfg.InMemory = new(true)
					return cfg
				},
				"",
			),
			Entry("Negative Gorp wait warning",
				func(cfg storage.LayerConfig) storage.LayerConfig {
					cfg.GorpWaitWarning = -time.Millisecond
					return cfg
				},
				"gorp_wait_warning",
			),
			Entry("Background disk rate of zero",
				func(cfg storage.LayerConfig) storage.LayerConfig {
					cfg.BackgroundDiskRate = new(telem.Size(0))
					return cfg
				},
				"background_disk_rate",
			),
			Entry("Invalid permissions",
				func(cfg storage.LayerConfig) storage.LayerConfig {
					cfg.Perm = 0
					return cfg
				},
				"permissions",
			),
			Entry("Valid config", func(cfg storage.LayerConfig) storage.LayerConfig {
				return cfg
			}, ""),
			Entry("Version not set",
				func(cfg storage.LayerConfig) storage.LayerConfig {
					cfg.Version = ""
					return cfg
				},
				"version",
			),
			Entry("Version with a v prefix",
				func(cfg storage.LayerConfig) storage.LayerConfig {
					cfg.Version = "v0.60.0"
					return cfg
				},
				"version",
			),
			Entry("Version not set, mem-backed",
				func(cfg storage.LayerConfig) storage.LayerConfig {
					cfg.Version = ""
					cfg.InMemory = new(true)
					return cfg
				},
				"",
			),
		)
	})
})
