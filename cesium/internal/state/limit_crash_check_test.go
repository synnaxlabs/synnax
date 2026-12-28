// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state_test

import (
	"context"
	"io"
	"os"
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	. "github.com/synnaxlabs/x/testutil"
)

// logSize is the size of the log files of these specs.
const logSize = 8 * log.DeleteReserve

// noNextLog prepares no next log file, so every entry stays in log 1.
func noNextLog(uint64) error { return errors.New("no next log") }

// crashImages returns a disk with log 1 prepared on it, and a function that returns the
// crash images of that disk so far, one after each write and each sync of a file.
// runKey picks what each crash keeps.
func crashImages(runKey uint64) (fs *Interceptor, images func() []xfs.FS) {
	GinkgoHelper()
	var (
		mu    sync.Mutex
		taken []xfs.FS
		disk  = MustSucceed(fault.New(fault.Config{}))
	)
	Expect(log.Prepare(disk, 1, logSize)).To(Succeed())
	fs = Intercept(disk)
	fs.After(On(OpWriteAt, OpSync), func(*Call) {
		mu.Lock()
		defer mu.Unlock()
		taken = append(taken, MustSucceed(disk.Crash(fault.CrashConfig{
			RunKey:            runKey + uint64(len(taken)),
			EntrySurvivalRate: 0.5,
			DataSurvivalRate:  0.5,
		})))
	})
	return fs, func() []xfs.FS {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(taken)
	}
}

// replayInto replays the valid frames of log 1 in image into s, whose next entry is
// next. It returns the sequence of the entry after the last that it replayed, and the
// first refusal.
func replayInto(s *state.State, image xfs.FS, next uint64) (uint64, error) {
	GinkgoHelper()
	f := MustSucceed(image.Open(log.Name(1), os.O_RDONLY))
	defer func() { Expect(f.Close()).To(Succeed()) }()
	size := MustSucceed(f.Stat()).Size()
	// A frame that fails its decode ends the valid frames, unless the log wrote a mark
	// there and goes on at the next block boundary.
	at := int64(log.FramesStart)
	for at+log.FrameHeaderSize <= size {
		fr, ok := readFrame(f, size, at)
		if !ok {
			aligned := (at + log.BlockSize - 1) &^ (log.BlockSize - 1)
			if aligned == at || aligned+log.FrameHeaderSize > size {
				return next, nil
			}
			at = aligned
			if fr, ok = readFrame(f, size, at); !ok {
				return next, nil
			}
		}
		seq := fr.Sequence
		for off := 0; off < len(fr.Entries); seq++ {
			var d log.Decoder
			n := MustSucceed(d.Reset(fr.Entries[off:]))
			var records []log.Record
			for {
				r, ok := MustSucceed2(d.Next())
				if !ok {
					break
				}
				records = append(records, r)
			}
			if err := s.Replay(seq, records); err != nil {
				return next, err
			}
			off, next = off+n, seq+1
		}
		at += int64(fr.Size())
	}
	return next, nil
}

// readFrame reads the frame at at from f, a log of size bytes, and reports whether it
// decodes.
func readFrame(f io.ReaderAt, size, at int64) (log.Frame, bool) {
	GinkgoHelper()
	b := make([]byte, log.FrameHeaderSize)
	MustSucceed(f.ReadAt(b, at))
	n, ok := log.FrameSize(b)
	if !ok || at+int64(n) > size {
		return log.Frame{}, false
	}
	b = make([]byte, n)
	MustSucceed(f.ReadAt(b, at))
	fr, err := log.DecodeFrame(b, 7, 1, uint64(at))
	return fr, err == nil
}

var _ = Describe("Check: a Reserve at each crash point", func() {
	It("Should replay with no value above a durable Reserve limit at each crash point",
		func() {
			for runKey := range uint64(4) {
				fs, images := crashImages(runKey)
				st, l, stop := runLogged(fs, noNextLog)
				// 40 identities cross the first Reserve block of 16 and the next of
				// 1,024.
				keys := make([]uint32, 40)
				for i := range keys {
					keys[i] = uint32(5 + i)
				}
				w := MustSucceed(
					st.OpenWriter(
						context.Background(),
						clockWriter(10, false, keys...),
					),
				)
				for _, key := range keys {
					id := MustSucceed(w.NewSegment(key))
					MustSucceed(appendTo(l, create(id, key, 5)).Wait())
				}
				Expect(w.Close()).To(Succeed())
				stop()
				taken := images()
				Expect(len(taken)).To(BeNumerically(">", 40))
				for i, image := range taken {
					s := MustSucceed(state.Open(config(&appended{}), head(1, 1)))
					Expect(replayInto(s, image, 1)).Error().To(
						Succeed(),
						"run key %d, crash image %d of %d",
						runKey,
						i,
						len(taken),
					)
				}
			}
		},
	)
})
