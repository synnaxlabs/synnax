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
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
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
		fs, key, last = xfs.NewMem(), GenerateChannelKey(), 0
	})
	// open opens the database with the identity that the root holds, or with opts in
	// its place.
	open := func(ctx context.Context, opts ...cesium.Option) (*cesium.DB, error) {
		if len(opts) == 0 {
			opts = []cesium.Option{heldIdentity(fs)}
		}
		return cesium.Open(ctx, "", append([]cesium.Option{
			cesium.WithFS(fs),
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
		return MustBeOK(log.HeaderDB(b)) != 0
	}
	// commitTo commits one sample at a time until log g is live, waits for head g and
	// for the log that the next switch takes, then commits one more.
	commitTo := func(ctx context.Context, g uint64) {
		GinkgoHelper()
		session(ctx, func(db *cesium.DB) {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    map[cesium.ChannelKey]telem.DataType{key: telem.TimestampT},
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
	// expectRefused expects two opens to fail with match and to change no file.
	expectRefused := func(ctx context.Context, match OmegaMatcher) {
		GinkgoHelper()
		before := filesOf(fs)
		for range 2 {
			Expect(open(ctx)).Error().To(match)
			Expect(filesOf(fs)).To(Equal(before))
		}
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
			expectRefused(ctx, And(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring(
					"log 2 is missing or holds no header that passes its checks",
				)),
			))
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
			Expect(filesOf(fs)).To(HaveKey(MatchRegexp(name)))
			expectRefused(ctx, And(
				MatchError(place.ErrCorrupt),
				MatchError(MatchRegexp(
					"the root holds "+name+", and the heads and logs of its "+
						"database are lost",
				)),
			))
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
			Expect(oldlayout.Write(fs, oldlayout.Key{
				Channel: oldlayout.Channel{
					Key:      key,
					IsIndex:  true,
					DataType: telem.TimestampT,
					Version:  3,
				},
				Counter: 1,
				Pointers: []oldlayout.Pointer{{
					TimeRange: telem.SecondTS.Range(3*telem.SecondTS + 1),
					File:      1,
					Size:      24,
				}},
				Files: map[uint16][]byte{1: telem.NewSeriesSecondsTSV(1, 2, 3).Data},
			})).To(Succeed())
			dir := strconv.FormatUint(uint64(key), 10)
			Expect(xfs.WriteFile(fs, dir+"/channel", []byte{1})).To(Succeed())
			Expect(xfs.WriteFile(fs, log.Name(1), make([]byte, log.BlockSize))).
				To(Succeed())
			before := filesOf(fs)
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
			Expect(filesOf(fs)).To(HaveKey(MatchRegexp(`\.head$`)))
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
			expectRefused(ctx, And(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring(message)),
			))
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
			"when head 2 is damaged, log 1 holds only zeros, and log 2 holds the samples",
			"log 1 is missing or holds no header that passes its checks",
			func() {
				commitTo(context.Background(), 2)
				damage(2)
				zero(1)
			},
		),
		Entry(
			"when each head is missing and logs 1 and 2 hold the samples",
			"no head of the database passes its checks: generations [], with logs [1 2 3]",
			func() {
				commitTo(context.Background(), 2)
				remove(checkpoint.Name(1))
				remove(checkpoint.Name(2))
			},
		),
		Entry(
			"when head 1 is missing, log 1 holds the samples, and log 2 is there",
			"no head of the database passes its checks: generations [], with logs [1 2]",
			func() {
				commitTo(context.Background(), 1)
				remove(checkpoint.Name(1))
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
			before := filesOf(fs)
			disk := Intercept(fs)
			disk.Add(badRead(log.Name(1), from, zeroBytes))
			fs = disk
			Expect(open(ctx)).Error().To(And(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring(message)),
			))
			Expect(filesOf(fs)).To(Equal(before))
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
			expectRefused(ctx, And(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring(message)),
			))
			Expect(xfs.WriteFile(fs, log.Name(2), saved)).To(Succeed())
			expectWhole(ctx)
		},
		Entry("and a frame of it does", "log 2 holds a valid frame", func() {}),
		Entry("nor any frame of it", "no header of log 2 passes", func() {
			zero(2)
			write(log.Name(2), minLogFileSize-1, []byte{1})
		}),
	)

	// wrongRead makes read n of the bytes of log g up to end wrong, and returns a check
	// that the read came.
	wrongRead := func(g uint64, end, n int64) func() {
		var reads atomic.Int64
		disk := Intercept(fs)
		disk.Add(readsOf(log.Name(g)), func(c *Call, next func() error) error {
			err := next()
			if c.Offset+int64(len(c.Data)) == end && reads.Add(1) == n {
				c.Data[len(c.Data)-1] ^= 1
			}
			return err
		})
		fs = disk
		return func() {
			GinkgoHelper()
			Expect(reads.Load()).To(BeNumerically(">=", n))
		}
	}
	// expectZeros expects log g to hold only zeros.
	expectZeros := func(g uint64) {
		GinkgoHelper()
		Expect(MustSucceed(xfs.ReadFile(fs, log.Name(g)))).
			To(Equal(make([]byte, minLogFileSize)))
	}

	DescribeTable("Should open when one read of the log that the next switch takes is "+
		"wrong",
		func(ctx SpecContext, n int64) {
			commitTo(ctx, 2)
			expectZeros(3)
			expectRead := wrongRead(3, minLogFileSize, n)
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
			expectZeros(1)
			expectRead := wrongRead(1, minLogFileSize, n)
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
		var syncs atomic.Int64
		cached := Intercept(disk)
		cached.Add(On(OpSync), func(_ *Call, next func() error) error {
			if syncs.Add(1) > 1 {
				return nil
			}
			return next()
		})
		Expect(checkpoint.Write(cached, 1, 1, &state.Snapshot{})).To(Succeed())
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

	// cutPower fails each sync of log 2 after the first passed ones, as a power cut
	// does. lose zeros the writes since the last sync that passed.
	cutPower := func(passed int64, lose bool) {
		faults := &syncFaults{}
		faults.lose.Store(lose)
		var syncs atomic.Int64
		disk := Intercept(syncFaultFS{FS: fs, faults: faults})
		disk.Add(func(c *Call) bool {
			return c.Op == OpSync && c.Path == log.Name(2)
		}, func(_ *Call, next func() error) error {
			if syncs.Add(1) > passed {
				faults.logSyncs.Store(true)
			}
			return next()
		})
		fs = disk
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
			expectZeros(3)
			change()
			disk, image := fs, xfs.NewMem()
			Expect(xfs.CopyDir(disk, image, "")).To(Succeed())
			fs = image
			want := count(ctx)
			fs = disk
			cutPower(int64(passed), true)
			wrongRead(2, log.HeaderCopy+log.HeaderSize, int64(wrong))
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
		disk := fs
		// The open stops at its last sync of log 2, before the Restart, and keeps the
		// writes before that sync.
		cutPower(1, false)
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
		expectRefused(ctx, And(
			MatchError(checkpoint.ErrUnknown),
			Not(MatchError(place.ErrCorrupt)),
		))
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
				expectRefused(ctx, And(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring(fmt.Sprintf("log %d is missing", g))),
				))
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
		disk := Intercept(fs)
		disk.After(func(c *Call) bool {
			return c.Op == OpOpen && c.Flag == os.O_RDONLY &&
				strings.HasSuffix(c.Path, ".head")
		}, func() { reads.Add(1) })
		fs = disk
		db := MustSucceed(open(ctx, cesium.WithIdentity(id)))
		Expect(reads.Load()).To(BeEquivalentTo(1))
		Expect(db.Close(ctx)).To(Succeed())
	})
})
