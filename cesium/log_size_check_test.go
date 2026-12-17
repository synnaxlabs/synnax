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
	"math/rand/v2"
	"os"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// noNextLogFS refuses to create the file of log 2, as a disk with no room for it does,
// and keeps in end the furthest end of a write to the file of log 1.
type noNextLogFS struct {
	xfs.FS
	end *atomic.Int64
}

func (f noNextLogFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil || name != "" {
		return sub, err
	}
	return noNextLogFS{FS: sub, end: f.end}, nil
}

func (f noNextLogFS) Open(name string, flag int) (xfs.File, error) {
	switch {
	case name == log.Name(2) && flag&os.O_CREATE != 0:
		return nil, errors.New("no room for log 2")
	case name == log.Name(1):
		file, err := f.FS.Open(name, flag)
		if err != nil {
			return nil, err
		}
		return liveLogFile{File: file, end: f.end}, nil
	}
	return f.FS.Open(name, flag)
}

// openClock creates the index clock and opens a writer of it. The commit it returns
// writes the sample at second, commits it, and syncs it, which takes one block of the
// log.
func openClock(
	ctx context.Context,
	db *cesium.DB,
	clock cesium.ChannelKey,
) (*cesium.Writer, func(second telem.TimeStamp) error) {
	GinkgoHelper()
	Expect(db.CreateChannel(ctx, cesium.Channel{
		Key:      clock,
		IsIndex:  true,
		DataType: telem.TimestampT,
	})).To(Succeed())
	w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: []cesium.ChannelKey{clock},
		Clock:    clock,
		Start:    telem.SecondTS,
	}))
	return w, func(second telem.TimeStamp) error {
		if _, _, err := w.Write(ctx, telem.UnaryFrame(
			clock,
			telem.NewSeriesSecondsTSV(second),
		), nil); err != nil {
			return err
		}
		if _, _, err := w.Commit(ctx, nil); err != nil {
			return err
		}
		return w.Sync(ctx)
	}
}

// fillLog creates the index clock and commits one synced sample of it at a time until
// done reports true or the log refuses a commit. It returns the error of done or of the
// refused commit.
func fillLog(
	ctx context.Context,
	db *cesium.DB,
	clock cesium.ChannelKey,
	done func() (bool, error),
) error {
	GinkgoHelper()
	w, commit := openClock(ctx, db, clock)
	var (
		full bool
		err  error
	)
	for second := telem.TimeStamp(1); ; second++ {
		if full, err = done(); full || err != nil {
			break
		}
		if err = commit(second); err != nil {
			break
		}
	}
	return errors.Join(err, w.Close(ctx))
}

// endsPast reports whether a write to log 1 ended past n.
func endsPast(end *atomic.Int64, n int64) func() (bool, error) {
	return func() (bool, error) { return end.Load() > n, nil }
}

var _ = Describe("Check: the next log of a recovery past three quarters of a small log",
	func() {
		const size = minLogFileSize
		full := MatchError(ContainSubstring("does not fit in log 1: log file is full"))
		// recovered opens fs, which recovers it, and returns the bytes of log 2 before
		// the DB runs, or nil when there is no log 2.
		recovered := func(ctx context.Context, fs xfs.FS) []byte {
			GinkgoHelper()
			db := MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs),
				cesium.WithPointerLog(),
				cesium.WithRandom(rand.NewPCG(1, 2)),
				cesium.WithLogFileSize(telem.Size(size)),
			))
			var b []byte
			if MustSucceed(fs.Exists(log.Name(2))) {
				b = MustSucceed(xfs.ReadFile(fs, log.Name(2)))
			}
			Expect(errors.Join(GoRun(ctx, db.Run)(), db.Close(ctx))).To(Succeed())
			return b
		}
		// opened opens and runs a DB on a disk where log 2 cannot be made, so the DB
		// never switches. It returns the disk, the DB, the end of the writes to log 1
		// after the open, and the stop of Run.
		opened := func(
			ctx SpecContext,
		) (*fault.FS, *cesium.DB, *atomic.Int64, func() error) {
			GinkgoHelper()
			disk := MustSucceed(fault.New(fault.Config{}))
			end := &atomic.Int64{}
			db := MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(noNextLogFS{FS: disk, end: end}),
				cesium.WithPointerLog(),
				cesium.WithRandom(rand.NewPCG(1, 2)),
				cesium.WithLogFileSize(telem.Size(size)),
			))
			// The open fills log 1 with zeros.
			end.Store(0)
			return disk, db, end, GoRun(ctx, db.Run)
		}

		It(
			"Should keep the Restart in a full log, whose last two blocks only marks "+
				"and the Restart may take",
			func(ctx SpecContext) {
				disk, db, _, stop := opened(ctx)
				Expect(fillLog(ctx, db, 1, func() (bool, error) {
					return false, nil
				})).To(full)
				// The commits stop at the delete reserve, which deletes then fill.
				channels := make([]cesium.Channel, 400)
				for i := range channels {
					channels[i] = cesium.Channel{
						Key:      cesium.ChannelKey(1000 + i),
						IsIndex:  true,
						DataType: telem.TimestampT,
					}
				}
				Expect(db.CreateChannel(ctx, channels...)).To(Succeed())
				var err error
				for i := 0; err == nil; i++ {
					Expect(i).To(BeNumerically("<", len(channels)))
					err = db.Delete([]cesium.ChannelKey{channels[i].Key})
				}
				Expect(err).To(full)
				image := MustSucceed(disk.Crash(fault.CrashConfig{}))
				Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
				Expect(recovered(ctx, image)).To(BeNil())
			},
		)

		It("Should switch to a whole new log of the log file size",
			func(ctx SpecContext) {
				disk, db, end, stop := opened(ctx)
				Expect(
					fillLog(ctx, db, 1, endsPast(end, size/4*3+32*log.BlockSize)),
				).To(Succeed())
				image := MustSucceed(disk.Crash(fault.CrashConfig{}))
				Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
				Expect(log.Prepare(image, 2, size)).To(Succeed())
				b := recovered(ctx, image)
				Expect(b).To(HaveLen(int(size)))
				// The switch writes the header of log 2.
				Expect(b[:log.HeaderSize]).ToNot(Equal(make([]byte, log.HeaderSize)))
				// The head of log 2 must not hold the Restart that log 2 holds.
				Expect(recovered(ctx, image)).To(HaveLen(int(size)))
			})
	})
