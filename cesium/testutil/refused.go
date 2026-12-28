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
	f := MustSucceed(fs.Open(log.Name(generation), os.O_RDWR))
	defer func() { Expect(f.Close()).To(Succeed()) }()
	b := make([]byte, MustSucceed(f.Stat()).Size())
	MustSucceed(f.ReadAt(b, 0))
	db := MustBeOK(log.HeaderDB(b))
	h := MustSucceed(log.DecodeHeader(b, db, generation, 0))
	out, prev := b[:log.FramesStart:log.FramesStart], h.CRC()
	end := int64(log.FramesStart)
	for at := log.NextMagic(b, 0, end); at >= 0; at = log.NextMagic(b, 0, end) {
		fr := MustSucceed(log.DecodeFrame(b[at:], db, generation, uint64(at)))
		end = at + int64(fr.Size())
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
		start := len(out)
		out = fr.Append(out, db, generation, uint64(start))
		prev = MustSucceed(
			log.DecodeFrame(out[start:], db, generation, uint64(start)),
		).CRC
	}
	Expect(len(out)).To(BeNumerically("<=", len(b)))
	MustSucceed(f.WriteAt(append(out, make([]byte, len(b)-len(out))...), 0))
	Expect(f.Sync()).To(Succeed())
}

// AppendRecord appends an entry that holds only r to the pointer log generation of fs,
// the root of a closed DB.
func AppendRecord(fs xfs.FS, generation uint64, r log.Record) {
	GinkgoHelper()
	f := MustSucceed(fs.Open(log.Name(generation), os.O_RDWR))
	defer func() { Expect(f.Close()).To(Succeed()) }()
	b := make([]byte, MustSucceed(f.Stat()).Size())
	MustSucceed(f.ReadAt(b, 0))
	db := MustBeOK(log.HeaderDB(b))
	h := MustSucceed(log.DecodeHeader(b, db, generation, 0))
	end, next := int64(log.FramesStart), log.Frame{
		Count: 1, Sequence: h.Sequence, PrevCRC: h.CRC(),
	}
	for at := log.NextMagic(b, 0, end); at >= 0; at = log.NextMagic(b, 0, end) {
		fr := MustSucceed(log.DecodeFrame(b[at:], db, generation, uint64(at)))
		end = at + int64(fr.Size())
		next.Sequence, next.PrevCRC = fr.Sequence+uint64(fr.Count), fr.CRC
	}
	var e log.Entry
	e.Add(r)
	next.Entries = e.Bytes()
	MustSucceed(f.WriteAt(next.Append(nil, db, generation, uint64(end)), end))
	Expect(f.Sync()).To(Succeed())
}
