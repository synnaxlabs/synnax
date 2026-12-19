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
	"context"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"os"
	"path"
	"strconv"
	"strings"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Recovery of a root with a missing log", func() {
	var (
		fs  xfs.FS
		key cesium.ChannelKey
		// last is the second of the last sample committed to key, which holds one in
		// each second from 1.
		last int
	)
	BeforeEach(func() {
		DeferCleanup(func() { fs = nil })
	})
	BeforeEach(func() { DeferCleanup(func() { fs, key, last = nil, 0, 0 }) })
	BeforeEach(func() { fs, key = xfs.NewMem(), GenerateChannelKey() })
	// open opens the database with the identity that the root holds, or with opts in
	// its place.
	open := func(ctx context.Context, opts ...cesium.Option) (*cesium.DB, error) {
		if len(opts) == 0 {
			opts = []cesium.Option{heldIdentity(fs)}
		}
		return cesium.Open(ctx, "", append([]cesium.Option{
			cesium.WithFS(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		}, opts...)...)
	}
	// session opens the database, runs fn on it, and closes it.
	session := func(ctx context.Context, fn func(db *cesium.DB)) {
		GinkgoHelper()
		db := MustSucceed(open(ctx))
		stop := StartRun(db.Run)
		fn(db)
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	}
	// live reports whether a switch made log g live. Before it, the log is short or
	// holds only zeros.
	live := func(g uint64) bool {
		GinkgoHelper()
		if !MustSucceed(fs.Exists(log.Name(g))) {
			return false
		}
		f := MustSucceed(fs.Open(log.Name(g), os.O_RDONLY))
		b := make([]byte, log.HeaderSize)
		if MustSucceed(f.Stat()).Size() >= log.HeaderSize {
			MustSucceed(f.ReadAt(b, 0))
		}
		Expect(f.Close()).To(Succeed())
		return MustBeOk(log.HeaderDB(b)) != 0
	}
	// commitTo commits one sample at a time until log g is live, waits for head g and
	// for the log that the next switch takes, then commits one more.
	commitTo := func(ctx context.Context, g uint64) {
		GinkgoHelper()
		session(ctx, func(db *cesium.DB) {
			if last == 0 {
				Expect(db.CreateChannel(ctx, cesium.Channel{
					Key:      key,
					IsIndex:  true,
					DataType: telem.TimestampT,
				})).To(Succeed())
			}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock:    key,
				Channels: []cesium.ChannelKey{key},
				Start:    telem.TimeStamp(last+1) * telem.SecondTS,
			}))
			commit := func() {
				GinkgoHelper()
				last++
				MustSucceed2(w.Write(ctx, telem.UnaryFrame(
					key,
					telem.NewSeriesSecondsTSV(telem.TimeStamp(last)),
				), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Sync(ctx)).To(Succeed())
			}
			for !live(g) {
				commit()
			}
			for _, name := range []string{checkpoint.Name(g), log.Name(g + 1)} {
				Eventually(func() (bool, error) { return fs.Exists(name) }).
					Should(BeTrue())
			}
			commit()
			Expect(w.Close(ctx)).To(Succeed())
		})
	}
	// expectWhole expects the database to open with every sample.
	expectWhole := func(ctx context.Context) {
		GinkgoHelper()
		session(ctx, func(db *cesium.DB) {
			Expect(MustSucceed(db.Read(
				ctx,
				telem.TimeRangeMax,
				key,
			)).Len()).To(BeEquivalentTo(last))
		})
	}
	// files returns the bytes of each file of fs, by path.
	files := func() map[string][]byte {
		GinkgoHelper()
		out := make(map[string][]byte)
		var walk func(dir string)
		walk = func(dir string) {
			for _, info := range MustSucceed(fs.List(dir)) {
				name := path.Join(dir, info.Name())
				if info.IsDir() {
					walk(name)
					continue
				}
				out[name] = MustSucceed(xfs.ReadFile(fs, name))
			}
		}
		walk("")
		return out
	}
	// write writes b at off of the file name.
	write := func(name string, off int64, b []byte) {
		GinkgoHelper()
		f := MustSucceed(fs.Open(name, os.O_RDWR))
		MustSucceed(f.WriteAt(b, off))
		Expect(f.Close()).To(Succeed())
	}
	// damage makes head g fail its checks, as a bad sector does.
	damage := func(g uint64) {
		GinkgoHelper()
		write(checkpoint.Name(g), 40, []byte{0xFF})
	}
	// cut makes head g incomplete, as a crash during its write does.
	cut := func(g uint64) {
		GinkgoHelper()
		write(checkpoint.Name(g), 0, make([]byte, 512))
	}
	remove := func(name string) {
		GinkgoHelper()
		Expect(fs.Remove(name)).To(Succeed())
	}

	// zero writes zeros over log g.
	zero := func(g uint64) {
		GinkgoHelper()
		write(log.Name(g), 0, make([]byte, minLogFileSize))
	}

	DescribeTable("Should refuse each open, and change no file",
		func(ctx SpecContext, lose func()) {
			commitTo(ctx, 2)
			saved := MustSucceed(xfs.ReadFile(fs, log.Name(2)))
			lose()
			before := files()
			for range 2 {
				Expect(open(ctx)).Error().To(And(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring(
						"log 2 is missing or holds no header that passes its checks",
					)),
				))
				Expect(files()).To(Equal(before))
			}
			// The refusal keeps what a copy of the log needs to read whole again.
			Expect(xfs.WriteFile(fs, log.Name(2), saved)).To(Succeed())
			expectWhole(ctx)
		},
		Entry("when its head is damaged", func() {
			damage(2)
			remove(log.Name(2))
		}),
		Entry("when its head is damaged and no later log is there", func() {
			damage(2)
			remove(log.Name(2))
			remove(log.Name(3))
		}),
		Entry("when its head is not complete", func() {
			cut(2)
			remove(log.Name(2))
		}),
		Entry("when the log after it is there", func() {
			remove(checkpoint.Name(2))
			remove(log.Name(2))
			Expect(fs.Exists(log.Name(3))).To(BeTrue())
		}),
		Entry("when the log holds only zeros", func() {
			damage(2)
			zero(2)
		}),
		Entry("when its head is in use", func() { remove(log.Name(2)) }),
		Entry("when the log is of another database", func() {
			damage(2)
			zero(2)
			write(log.Name(2), 0, log.Header{
				DB:         1,
				Generation: 2,
				Size:       minLogFileSize,
			}.Encode(0))
		}),
	)

	DescribeTable(
		"Should refuse each open of a root that holds data and no head or log, "+
			"and change no file",
		func(ctx SpecContext, name string, also func()) {
			commitTo(ctx, 2)
			for _, info := range MustSucceed(fs.List("")) {
				if ext := path.Ext(info.Name()); ext == ".head" || ext == ".log" {
					remove(info.Name())
				}
			}
			also()
			before := files()
			Expect(before).To(HaveKey(MatchRegexp(name)))
			for range 2 {
				Expect(open(ctx)).Error().To(And(
					MatchError(place.ErrCorrupt),
					MatchError(MatchRegexp(
						"the root holds "+name+", and the heads and logs of its "+
							"database are lost",
					)),
				))
				Expect(files()).To(Equal(before))
			}
		},
		Entry("when a segment is left", `\d+/[0-9a-f]{16}\.seg`, func() {}),
		Entry("when a segment is left beside a create that a crash cut short",
			`\d+/[0-9a-f]{16}\.seg`,
			func() {
				Expect(xfs.WriteFile(fs, log.Name(1), make([]byte, log.BlockSize))).
					To(Succeed())
				Expect(xfs.WriteFile(fs, checkpoint.Name(1), nil)).To(Succeed())
			},
		),
		Entry("when only a part is left", `[0-9a-f]{16}\.part`, func() {
			dir := strconv.FormatUint(uint64(key), 10)
			for _, info := range MustSucceed(fs.List(dir)) {
				remove(path.Join(dir, info.Name()))
			}
			Expect(xfs.WriteFile(fs, "0000000000000001.part", []byte{1})).
				To(Succeed())
		}),
	)

	It("Should convert a root that a crash cut short before a convert wrote a "+
		"segment, part, or head as the old layout, not refuse it as lost data",
		func(ctx SpecContext) {
			db := MustSucceed(cesium.Open(ctx, "", cesium.WithFS(fs)))
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key:      key,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock:    key,
				Channels: []cesium.ChannelKey{key},
				Start:    telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.UnaryFrame(
				key,
				telem.NewSeriesSecondsTSV(1, 2, 3),
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			dir := strconv.FormatUint(uint64(key), 10)
			Expect(xfs.WriteFile(fs, dir+"/channel", []byte{1})).To(Succeed())
			Expect(xfs.WriteFile(fs, log.Name(1), make([]byte, log.BlockSize))).
				To(Succeed())
			before := files()
			Expect(before).To(HaveKey(dir + "/meta.json"))
			Expect(before).To(HaveKey(MatchRegexp(`\.domain$`)))
			Expect(before).ToNot(HaveKey(MatchRegexp(`\.(seg|chk|part|head)$`)))
			session(ctx, func(db *cesium.DB) {
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
				var data []byte
				for _, s := range fr.Get(key).Series {
					data = append(data, s.Data...)
				}
				Expect(data).To(Equal(telem.NewSeriesSecondsTSV(1, 2, 3).Data))
			})
			Expect(files()).To(HaveKey(MatchRegexp(`\.head$`)))
		})

	It("Should open a new database in a root whose channel directory holds no file",
		func(ctx SpecContext) {
			Expect(MustSucceed(fs.Sub("1")).Exists("")).To(BeTrue())
			session(ctx, func(*cesium.DB) {})
			Expect(fs.Exists(checkpoint.Name(1))).To(BeTrue())
		})

	DescribeTable(
		"Should refuse each open of a root that lost its heads or log 1, and "+
			"change no file",
		func(ctx SpecContext, message string, lose func()) {
			session(ctx, func(db *cesium.DB) {
				Eventually(func() (bool, error) { return fs.Exists(log.Name(2)) }).
					Should(BeTrue())
			})
			lose()
			before := files()
			for range 2 {
				Expect(open(ctx)).Error().To(And(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring(message)),
				))
				Expect(files()).To(Equal(before))
			}
		},
		Entry(
			"when log 1 holds only zeros and log 2 is there",
			"log 1 is missing or holds no header that passes its checks",
			func() { zero(1) },
		),
		Entry(
			"when log 1 is missing and log 2 is there",
			"log 1 is missing or holds no header that passes its checks",
			func() { remove(log.Name(1)) },
		),
		Entry(
			"when log 1 is missing and no log 2 is there",
			"log 1 of the head is missing",
			func() {
				remove(log.Name(1))
				remove(log.Name(2))
			},
		),
		Entry(
			"when only a later frame of log 1 passes and no log 2 is there",
			"no header of log 1 passes",
			func() {
				session(context.Background(), func(*cesium.DB) {})
				remove(log.Name(2))
				write(log.Name(1), 0, make([]byte, log.FramesStart+log.FrameHeaderSize))
			},
		),
		Entry(
			"when no header and no frame of log 1 passes and no log 2 is there",
			"no header of log 1 passes",
			func() {
				remove(log.Name(2))
				// The length and the checksum of the first frame are at its start.
				write(log.Name(1), 0, make([]byte, log.FramesStart+16))
			},
		),
		Entry(
			"when head 1 is missing and log 1 holds a frame",
			"no head of the database passes its checks: generations [], with logs [1]",
			func() {
				remove(checkpoint.Name(1))
				remove(log.Name(2))
			},
		),
		Entry(
			"when head 1 is missing and log 1 holds a frame and no header",
			"no head of the database passes its checks: generations [], with logs [1]",
			func() {
				remove(checkpoint.Name(1))
				remove(log.Name(2))
				write(log.Name(1), 0, make([]byte, log.FramesStart))
			},
		),
		Entry(
			"when head 1 is missing, log 1 holds only zeros, and log 2 is there",
			"no head of the database passes its checks: generations [], with logs [1 2]",
			func() {
				remove(checkpoint.Name(1))
				zero(1)
			},
		),
		Entry(
			"when head 1 is not complete, log 1 is missing, and log 2 is there",
			"no head of the database passes its checks: generations [1], with logs [2]",
			func() {
				cut(1)
				remove(log.Name(1))
			},
		),
		Entry(
			"when head 1 is damaged, log 1 holds only zeros, and no log 2 is there",
			"no head of the database passes its checks: generations [1], with logs [1]",
			func() {
				damage(1)
				zero(1)
				remove(log.Name(2))
			},
		),
		Entry(
			"when no head is complete, head 2 is there, and log 1 holds only zeros",
			"no head of the database passes its checks: generations [1 2], with logs [1]",
			func() {
				cut(1)
				Expect(xfs.WriteFile(fs, checkpoint.Name(2), nil)).To(Succeed())
				zero(1)
				remove(log.Name(2))
			},
		),
	)

	DescribeTable("Should refuse a root whose log 1 reads as zeros only once",
		func(ctx SpecContext, message string, from int64, lose func()) {
			session(ctx, func(*cesium.DB) {})
			remove(log.Name(2))
			lose()
			before := files()
			fs = tailFS{FS: fs, from: from, done: &atomic.Bool{}}
			Expect(open(ctx)).Error().To(And(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring(message)),
			))
			Expect(files()).To(Equal(before))
		},
		Entry(
			"when no head is there",
			"generations [], with logs [1]",
			int64(0),
			func() { remove(checkpoint.Name(1)) },
		),
		Entry(
			"when no header of log 1 passes",
			"no header of log 1 passes",
			int64(log.FramesStart),
			func() { write(log.Name(1), 0, make([]byte, log.FramesStart)) },
		),
	)

	DescribeTable("Should refuse each open when no header of the newest log passes",
		func(ctx SpecContext, message string, frames func()) {
			commitTo(ctx, 2)
			// A crash before head 2 is complete leaves log 2 as the newest log.
			remove(checkpoint.Name(2))
			remove(log.Name(3))
			saved := MustSucceed(xfs.ReadFile(fs, log.Name(2)))
			write(log.Name(2), 0, make([]byte, log.FramesStart))
			frames()
			before := files()
			for range 2 {
				Expect(open(ctx)).Error().To(And(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring(message)),
				))
				Expect(files()).To(Equal(before))
			}
			Expect(xfs.WriteFile(fs, log.Name(2), saved)).To(Succeed())
			expectWhole(ctx)
		},
		Entry("and a frame of it does", "log 2 holds a valid frame", func() {}),
		Entry("nor any frame of it", "no header of log 2 passes", func() {
			zero(2)
			write(log.Name(2), minLogFileSize-1, []byte{1})
		}),
	)

	// wrongRead makes read n of the end of log g, which holds only zeros, wrong, and
	// returns a check that the read came.
	wrongRead := func(g uint64, n int64) func() {
		GinkgoHelper()
		Expect(MustSucceed(xfs.ReadFile(fs, log.Name(g)))).
			To(Equal(make([]byte, minLogFileSize)))
		reads := &atomic.Int64{}
		fs = wrongReadFS{
			FS:    fs,
			name:  log.Name(g),
			end:   minLogFileSize,
			n:     n,
			reads: reads,
		}
		return func() {
			GinkgoHelper()
			Expect(reads.Load()).To(BeNumerically(">=", n))
		}
	}

	DescribeTable("Should open when one read of the log that the next switch takes is "+
		"wrong",
		func(ctx SpecContext, n int64) {
			commitTo(ctx, 2)
			expectRead := wrongRead(3, n)
			expectWhole(ctx)
			expectRead()
		},
		Entry("the first", int64(1)),
		Entry("the second", int64(2)),
	)

	DescribeTable(
		"Should start a database whose create was cut when one read of log 1 "+
			"is wrong",
		func(ctx SpecContext, n int64, headCut bool) {
			Expect(log.Prepare(fs, 1, minLogFileSize)).To(Succeed())
			Expect(checkpoint.Write(fs, 1, 1, &state.Snapshot{})).To(Succeed())
			if headCut {
				cut(1)
			}
			expectRead := wrongRead(1, n)
			commitTo(ctx, 1)
			expectWhole(ctx)
			expectRead()
		},
		Entry("the first, before head 1 was complete", int64(1), true),
		Entry("the second, before head 1 was complete", int64(2), true),
		Entry("the first, after head 1 was complete", int64(1), false),
		Entry("the second, after head 1 was complete", int64(2), false),
	)

	It("Should keep head 1 when a power cut follows the first frame, though its last "+
		"sync was lost", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		Expect(log.Prepare(disk, 1, minLogFileSize)).To(Succeed())
		// A process that dies before that sync leaves the header sector of head 1 in
		// the page cache.
		Expect(checkpoint.Write(
			lostSyncFS{FS: disk, syncs: &atomic.Int64{}},
			1,
			1,
			&state.Snapshot{},
		)).To(Succeed())
		fs = MustSucceed(disk.Crash(fault.CrashConfig{}))
		Expect(checkpoint.Read(fs, 1)).Error().To(MatchError(checkpoint.ErrIncomplete))
		fs = disk
		commitTo(ctx, 1)
		fs = MustSucceed(disk.Crash(fault.CrashConfig{}))
		expectWhole(ctx)
	})

	// count returns the number of samples of key in the root.
	count := func(ctx context.Context) (n int64) {
		GinkgoHelper()
		session(ctx, func(db *cesium.DB) {
			n = MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Len()
		})
		return n
	}

	DescribeTable(
		"Should open with no loss after a power cut stopped an open that wrote the "+
			"headers of a log with no frame again",
		func(ctx SpecContext, passed, torn, kept int, change func(), wrong int) {
			commitTo(ctx, 2)
			// A stop after the switch and the prepare of log 3, before head 2, leaves
			// log 2 with its headers and no frame.
			remove(checkpoint.Name(2))
			write(
				log.Name(2),
				log.FramesStart,
				make([]byte, minLogFileSize-log.FramesStart),
			)
			Expect(MustSucceed(xfs.ReadFile(fs, log.Name(3)))).
				To(Equal(make([]byte, minLogFileSize)))
			change()
			disk, image := fs, xfs.NewMem()
			Expect(xfs.CopyDir(disk, image, "")).To(Succeed())
			fs = image
			want := count(ctx)
			faults := &syncFaults{}
			faults.lose.Store(true)
			fs = wrongReadFS{
				FS: cutSyncFS{
					FS:     syncFaultFS{FS: disk, faults: faults},
					g:      2,
					passed: int64(passed),
					syncs:  &atomic.Int64{},
					faults: faults,
				},
				name:  log.Name(2),
				end:   log.HeaderCopy + log.HeaderSize,
				n:     int64(wrong),
				reads: &atomic.Int64{},
			}
			Expect(open(ctx)).Error().To(MatchError(errSyncFault))
			fs = disk
			b := MustSucceed(xfs.ReadFile(fs, log.Name(2)))
			zeros := make([]byte, log.HeaderSize)
			Expect(b[torn : torn+log.HeaderSize]).To(Equal(zeros))
			Expect(b[kept : kept+log.HeaderSize]).ToNot(Equal(zeros))
			Expect(count(ctx)).To(Equal(want))
		},
		Entry("at the sync of the copy at 0", 0, 0, log.HeaderCopy, func() {}, 0),
		Entry("at the sync of the second copy", 1, log.HeaderCopy, 0, func() {}, 0),
		Entry(
			"at the first sync, of the second copy, which failed its check",
			0,
			log.HeaderCopy,
			0,
			func() { write(log.Name(2), log.HeaderCopy, make([]byte, log.HeaderSize)) },
			0,
		),
		Entry(
			"at the first sync, of the copy at 0, which failed its check, after a "+
				"wrong read of the second copy",
			0,
			0,
			log.HeaderCopy,
			func() { write(log.Name(2), 0, make([]byte, log.HeaderSize)) },
			1,
		),
	)

	It("Should write no frame of the log before into a newest log with no frame "+
		"when an open writes its headers again", func(ctx SpecContext) {
		commitTo(ctx, 2)
		remove(checkpoint.Name(2))
		empty := make([]byte, minLogFileSize-log.FramesStart)
		write(log.Name(2), log.FramesStart, empty)
		disk, faults := fs, &syncFaults{}
		// The open stops at its last sync of log 2, before the Restart, and keeps the
		// writes before that sync.
		fs = cutSyncFS{
			FS:     syncFaultFS{FS: disk, faults: faults},
			g:      2,
			passed: 1,
			syncs:  &atomic.Int64{},
			faults: faults,
		}
		Expect(open(ctx)).Error().To(MatchError(errSyncFault))
		fs = disk
		Expect(MustSucceed(xfs.ReadFile(fs, log.Name(2)))[log.FramesStart:]).
			To(Equal(empty))
	})

	It("Should name the format of a head that only a newer version reads before its "+
		"lost log", func(ctx SpecContext) {
		commitTo(ctx, 2)
		b := MustSucceed(xfs.ReadFile(fs, checkpoint.Name(2)))[:512]
		version := binary.LittleEndian.Uint16(b[8:]) + 1
		binary.LittleEndian.PutUint16(b[8:], version)
		at := place.Head(binary.LittleEndian.Uint64(b[16:]), 2, 0, version)
		binary.LittleEndian.PutUint32(b[508:], at.Sum(b[:508]))
		write(checkpoint.Name(2), 0, b)
		remove(log.Name(2))
		before := files()
		Expect(open(ctx)).Error().To(And(
			MatchError(checkpoint.ErrUnknown),
			Not(MatchError(place.ErrCorrupt)),
		))
		Expect(files()).To(Equal(before))
	})

	// shorten makes log g the first n bytes of a log of another database, as a full
	// disk cuts a file.
	shorten := func(g uint64, n int) {
		GinkgoHelper()
		h := log.Header{DB: 1, Generation: g, Size: minLogFileSize}
		b := append(h.Encode(0), make([]byte, log.HeaderCopy)...)
		Expect(xfs.WriteFile(fs, log.Name(g), b[:n])).To(Succeed())
	}

	DescribeTable("Should open a root that lost no entry",
		func(ctx SpecContext, change func()) {
			commitTo(ctx, 2)
			change()
			expectWhole(ctx)
		},
		Entry("when the newest head is damaged and its log is there", func() {
			damage(2)
		}),
		Entry("when the newest head is not complete and its log is there", func() {
			cut(2)
		}),
		Entry("when the newest head is damaged and its log holds only the second copy "+
			"of its header", func() {
			damage(2)
			write(log.Name(2), 0, make([]byte, log.HeaderCopy))
		}),
		Entry("when the log that the next switch takes is missing", func() {
			damage(2)
			remove(log.Name(3))
		}),
		Entry("when the log that the next switch takes is empty", func() {
			damage(2)
			f := MustSucceed(fs.Open(log.Name(3), os.O_RDWR|os.O_TRUNC))
			Expect(f.Close()).To(Succeed())
		}),
		Entry("when the log that the next switch takes holds only zeros", func() {
			damage(2)
			Expect(MustSucceed(xfs.ReadFile(fs, log.Name(3)))).
				To(Equal(make([]byte, minLogFileSize)))
		}),
		Entry("when a crash tore the headers of the log that the next switch takes",
			func() {
				damage(2)
				h := log.Header{DB: 1, Generation: 3, Size: minLogFileSize}
				write(log.Name(3), 0, h.Encode(0)[:32])
			}),
		Entry("when the log that the next switch takes ends in its first header",
			func() {
				damage(2)
				shorten(3, log.HeaderSize/2)
			}),
		Entry("when the log that the next switch takes ends between its two headers",
			func() {
				damage(2)
				shorten(3, log.HeaderCopy-1)
			}),
		Entry("when the log that the next switch takes ends in its second header",
			func() {
				damage(2)
				shorten(3, log.HeaderCopy+log.HeaderSize/2)
			}),
	)

	It("Should open a root where a removed head before a missing log came back", func(
		ctx SpecContext,
	) {
		commitTo(ctx, 2)
		first := MustSucceed(xfs.ReadFile(fs, checkpoint.Name(1)))
		commitTo(ctx, 4)
		Expect(fs.Exists(log.Name(2))).To(BeFalse())
		Expect(xfs.WriteFile(fs, checkpoint.Name(1), first)).To(Succeed())
		expectWhole(ctx)
	})

	Context("Several logs after the head in use", func() {
		// Head 1 is the only head that passes, and logs 1 to 4 hold the samples.
		BeforeEach(func(ctx SpecContext) {
			older := make(map[string][]byte)
			for g := uint64(2); g <= 4; g++ {
				commitTo(ctx, g)
				older[log.Name(g-1)] = MustSucceed(xfs.ReadFile(fs, log.Name(g-1)))
				if g == 2 {
					older[checkpoint.Name(1)] = MustSucceed(
						xfs.ReadFile(fs, checkpoint.Name(1)),
					)
				}
			}
			for name, b := range older {
				Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
			}
			for g := uint64(2); g <= 4; g++ {
				if MustSucceed(fs.Exists(checkpoint.Name(g))) {
					damage(g)
				}
			}
		})

		It("Should open with every log there", func(ctx SpecContext) {
			expectWhole(ctx)
		})

		DescribeTable("Should refuse a root that lost one of them",
			func(ctx SpecContext, g uint64) {
				remove(log.Name(g))
				before := files()
				Expect(open(ctx)).Error().To(And(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring(fmt.Sprintf("log %d is missing", g))),
				))
				Expect(files()).To(Equal(before))
			},
			Entry("the first", uint64(2)),
			Entry("the middle one", uint64(3)),
			Entry("the last", uint64(4)),
		)
	})

	It("Should read the newest head once when no log is lost", func(ctx SpecContext) {
		commitTo(ctx, 2)
		id, _ := MustSucceed2(cesium.RootIdentity(fs))
		var reads atomic.Int64
		fs = headReadFS{FS: fs, reads: &reads}
		db := MustSucceed(open(ctx, cesium.WithIdentity(id)))
		Expect(reads.Load()).To(BeEquivalentTo(1))
		Expect(db.Close(ctx)).To(Succeed())
	})
})

// headReadFS counts the opens of head files for a read.
type headReadFS struct {
	xfs.FS
	reads *atomic.Int64
}

func (f headReadFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return headReadFS{FS: sub, reads: f.reads}, nil
}

func (f headReadFS) Open(name string, flag int) (xfs.File, error) {
	if strings.HasSuffix(name, ".head") && flag == os.O_RDONLY {
		f.reads.Add(1)
	}
	return f.FS.Open(name, flag)
}

// wrongReadFS wraps an FS so that read n of the file name that ends at offset end is
// wrong. No read is wrong when n is 0.
type wrongReadFS struct {
	xfs.FS
	name  string
	end   int64
	n     int64
	reads *atomic.Int64
}

func (f wrongReadFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil || name != "" {
		return sub, err
	}
	f.FS = sub
	return f, nil
}

func (f wrongReadFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || name != f.name {
		return file, err
	}
	return wrongReadFile{File: file, fs: f}, nil
}

type wrongReadFile struct {
	xfs.File
	fs wrongReadFS
}

func (f wrongReadFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(p, off)
	if off+int64(n) == f.fs.end && f.fs.reads.Add(1) == f.fs.n {
		p[n-1] ^= 1
	}
	return n, err
}

// lostSyncFS wraps an FS so that only its first file sync reaches the disk.
type lostSyncFS struct {
	xfs.FS
	syncs *atomic.Int64
}

func (f lostSyncFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return lostSyncFile{File: file, syncs: f.syncs}, nil
}

type lostSyncFile struct {
	xfs.File
	syncs *atomic.Int64
}

func (f lostSyncFile) Sync() error {
	if f.syncs.Add(1) > 1 {
		return nil
	}
	return f.File.Sync()
}

// cutSyncFS sets the logSyncs fault of faults at the sync of log g that follows passed
// syncs of it, as a power cut does. Over a syncFaultFS that loses its writes, that sync
// fails and zeros each write since the sync before it.
type cutSyncFS struct {
	xfs.FS
	g      uint64
	passed int64
	syncs  *atomic.Int64
	faults *syncFaults
}

func (f cutSyncFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS = sub
	return f, nil
}

func (f cutSyncFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || name != log.Name(f.g) {
		return file, err
	}
	return cutSyncFile{File: file, fs: f}, nil
}

type cutSyncFile struct {
	xfs.File
	fs cutSyncFS
}

func (f cutSyncFile) Sync() error {
	if f.fs.syncs.Add(1) > f.fs.passed {
		f.fs.faults.logSyncs.Store(true)
	}
	return f.File.Sync()
}
