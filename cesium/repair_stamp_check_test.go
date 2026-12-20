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
	"encoding/binary"
	"math/bits"
	"os"
	"strconv"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// stampFlips, while armed, clears the top set bit of target in the first read of each
// opened segment file that holds it at a sample boundary: a read fault that a second
// read does not repeat.
type stampFlips struct {
	mu      sync.Mutex
	armed   bool
	target  uint64
	flipped int
}

func (s *stampFlips) arm(armed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.armed = armed
}

func (s *stampFlips) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flipped
}

// apply flips target in p, read at file offset off, unless the file flipped one.
func (s *stampFlips) apply(done *bool, p []byte, off int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.armed || s.target == 0 || *done {
		return
	}
	for i := (8 - off%8) % 8; i+8 <= int64(len(p)); i += 8 {
		if binary.LittleEndian.Uint64(p[i:]) == s.target {
			v := s.target &^ (1 << (bits.Len64(s.target) - 1))
			binary.LittleEndian.PutUint64(p[i:], v)
			*done = true
			s.flipped++
			return
		}
	}
}

type stampFlipFS struct {
	xfs.FS
	flips *stampFlips
}

func (f stampFlipFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return stampFlipFS{FS: sub, flips: f.flips}, nil
}

func (f stampFlipFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".seg") {
		return file, err
	}
	return &stampFlipFile{File: file, flips: f.flips}, nil
}

type stampFlipFile struct {
	xfs.File
	flips *stampFlips
	done  bool
}

func (f *stampFlipFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(p, off)
	f.flips.apply(&f.done, p[:n], off)
	return n, err
}

var _ = Describe("Repair stamp check", func() {
	// repaired writes a session of n samples, damages the last byte of its data
	// segment, and takes the segments over in a second session. When flip is true, the
	// take over meets a one-time fault on each read of the stamp of sample before. It
	// returns the data samples of the first session that the repair keeps, and the
	// number of faults.
	repaired := func(ctx SpecContext, n, before int, flip bool) ([]int64, int) {
		GinkgoHelper()
		flips := &stampFlips{}
		fs := stampFlipFS{FS: xfs.NewMem(), flips: flips}
		db := MustOpenContext(
			cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs),
				cesium.WithPointerLog(),
				cesium.WithLogFileSize(minLogFileSize),
			),
		)
		stop := StartRun(db.Run)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		types := testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)
		// Data values differ from stamps, so only clock reads hold the target.
		start := 10 * telem.SecondTS
		stamps, values := make([]telem.TimeStamp, n), make([]int64, n)
		for i := range n {
			stamps[i] = start + telem.TimeStamp(i)*telem.MillisecondTS
			values[i] = int64(stamps[i]) + 1
		}
		if before >= 0 {
			flips.target = uint64(stamps[before])
		}
		session := func(at telem.TimeStamp, frame cesium.Frame) {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    at,
				Types:    types,
			}))
			MustSucceed2(w.Write(ctx, frame, nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
		session(start, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
		}))
		dir := MustSucceed(fs.Sub(strconv.Itoa(int(data))))
		var names []string
		for _, info := range MustSucceed(dir.List("")) {
			if strings.HasSuffix(info.Name(), ".seg") {
				names = append(names, info.Name())
			}
		}
		Expect(names).To(HaveLen(1))
		f := MustSucceed(dir.Open(names[0], os.O_RDWR))
		last := MustSucceed(f.Stat()).Size() - 1
		Expect(f.Truncate(last)).To(Succeed())
		Expect(f.Close()).To(Succeed())
		flips.arm(flip)
		later := 20 * telem.SecondTS
		session(later, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesV(later),
			telem.NewSeriesV(int64(later)),
		}))
		flips.arm(false)
		fr := MustSucceed(db.Read(ctx, start.Range(later), data))
		var kept []int64
		for _, s := range fr.Get(data).Series {
			for i := range int(s.Len()) {
				kept = append(kept, s.ValueAt[int64](i))
			}
		}
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		return kept, flips.count()
	}

	DescribeTable("Should keep the samples of each full checked block before a "+
		"damaged tail, also when a read of the stamp before the cut fails once",
		func(ctx SpecContext, n, before, kept int) {
			want, _ := repaired(ctx, n, before, false)
			Expect(want).To(HaveLen(kept))
			got, faults := repaired(ctx, n, before, true)
			if before >= 0 {
				Expect(faults).To(BeNumerically(">", 0), "a read of the stamp")
			}
			Expect(got).To(Equal(want))
		},
		// The cut falls at the start of the tail, so no full block is kept, and the
		// repair reads no stamp.
		Entry("a tail with no full block", 1_000, -1, 0),
		// The cut keeps the full block of 8,192 samples, whose last stamp the repair
		// reads.
		Entry("a tail after a full block", 10_000, 8_191, 8_192),
	)
})
