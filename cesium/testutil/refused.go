// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

// AppendRefusedSeal appends a Seal of a segment that no Create made to the first
// pointer log of fs, the root of a closed DB. The entry passes its checks, and the
// state refuses it.
func AppendRefusedSeal(fs xfs.FS) {
	GinkgoHelper()
	AppendRecord(fs, 1, &log.Seal{Segment: 1 << 40})
}

// ChangeLog writes the records that change returns in place of each record of the
// pointer log generation of fs, the root of a closed DB, and frames the log again.
func ChangeLog(
	fs xfs.FS,
	generation uint64,
	change func(log.Record) []log.Record,
) {
	GinkgoHelper()
	h, frames, _ := readLog(fs, generation)
	room := int(h.Size) - log.FramesStart
	out, prev := make([]byte, 0, room), h.CRC()
	for _, fr := range frames {
		var changed []byte
		for entries := fr.Entries; len(entries) > 0; {
			var (
				d log.Decoder
				e log.Entry
			)
			entries = entries[MustSucceed(d.Reset(entries)):]
			for r, ok := MustSucceed2(d.Next()); ok; r, ok = MustSucceed2(d.Next()) {
				for _, c := range change(r) {
					e.Add(c)
				}
			}
			changed = append(changed, e.Bytes()...)
		}
		fr.Entries, fr.PrevCRC = changed, prev
		out = fr.Append(out, h.DB, generation, uint64(log.FramesStart+len(out)))
		prev = fr.CRC
	}
	Expect(len(out)).To(BeNumerically("<=", room))
	// Zeros cover what is left of the old frames.
	writeLog(fs, generation, log.FramesStart, out[:room])
}

// AppendRecord appends an entry that holds only r to the pointer log generation of fs,
// the root of a closed DB.
func AppendRecord(fs xfs.FS, generation uint64, r log.Record) {
	GinkgoHelper()
	h, frames, end := readLog(fs, generation)
	next := log.Frame{Count: 1, Sequence: h.Sequence, PrevCRC: h.CRC()}
	if len(frames) > 0 {
		last := frames[len(frames)-1]
		next.Sequence, next.PrevCRC = last.Sequence+uint64(last.Count), last.CRC
	}
	var e log.Entry
	e.Add(r)
	next.Entries = e.Bytes()
	writeLog(fs, generation, end, next.Append(nil, h.DB, generation, uint64(end)))
}

// readLog returns the header of the pointer log generation of fs, its frames in order,
// and the end of the last one.
func readLog(fs xfs.FS, generation uint64) (log.Header, []log.Frame, int64) {
	GinkgoHelper()
	b := MustSucceed(xfs.ReadFile(fs, log.Name(generation)))
	h := MustSucceed(log.DecodeHeader(b, MustBeOK(log.HeaderDB(b)), generation, 0))
	var (
		frames []log.Frame
		end    = int64(log.FramesStart)
	)
	for at := log.NextMagic(b, 0, end); at >= 0; at = log.NextMagic(b, 0, end) {
		fr := MustSucceed(log.DecodeFrame(b[at:], h.DB, generation, uint64(at)))
		frames, end = append(frames, fr), at+int64(fr.Size())
	}
	return h, frames, end
}

// writeLog writes b at offset at of the pointer log generation of fs.
func writeLog(fs xfs.FS, generation uint64, at int64, b []byte) {
	GinkgoHelper()
	f := MustSucceed(fs.Open(log.Name(generation), os.O_RDWR))
	defer func() { Expect(f.Close()).To(Succeed()) }()
	MustSucceed(f.WriteAt(b, at))
	Expect(f.Sync()).To(Succeed())
}
