// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = DescribeTable("Marks after a recovered Restart",
	func(freeBlocks int64) {
		fs := xfs.NewMem()
		size := log.MinFileSizeAt(log.MinDeleteReserve)
		h := log.Header{DB: 1, Generation: 1, Sequence: 1, Size: uint64(size)}
		data := make([]byte, size)
		copy(data, h.Encode(0))
		copy(data[log.HeaderCopy:], h.Encode(log.HeaderCopy))
		pos := log.Position{Sequence: h.Sequence, PrevCRC: h.CRC()}
		var entry log.Entry
		entry.Add(&log.Restart{})
		next := size - freeBlocks*log.BlockSize
		for off := int64(log.FramesStart); off < next; off += log.BlockSize {
			frame := log.Frame{
				Sequence: pos.Sequence,
				PrevCRC:  pos.PrevCRC,
				Count:    1,
				Entries:  entry.Bytes(),
			}
			b := frame.Append(nil, h.DB, h.Generation, uint64(off))
			copy(data[off:], b)
			pos.End, pos.PrevCRC = off+int64(len(b)), frame.CRC
			pos.Sequence++
		}
		name := log.Name(h.Generation)
		Expect(xfs.WriteFile(fs, name, data)).To(Succeed())

		var covered []uint64
		l := MustSucceed(log.Resume(log.Config{
			FS: fs, DB: h.DB, Generation: h.Generation, Sequence: h.Sequence,
			DeleteReserve: log.MinDeleteReserve,
			Executor:      func(f func()) { f() },
			Prepare:       func(uint64) {},
			OnSwitched:    func(uint64) { Fail("unexpected log switch") },
			OnRefused:     func([]log.Record, error) { Fail("unexpected refusal") },
			OnDurable:     func(uint64, []log.Record) { Fail("unexpected entry") },
			OnCovered:     func(seq uint64) { covered = append(covered, seq) },
		}, pos))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		Expect(l.Run(ctx)).To(Succeed())
		Expect(l.Done()).To(BeClosed())

		got := MustSucceed(xfs.ReadFile(fs, name))
		Expect(int64(len(got))).To(Equal(size))
		if freeBlocks == 0 {
			Expect(covered).To(BeEmpty())
		} else {
			Expect(covered).To(Equal([]uint64{pos.Sequence}))
			mark := log.Frame{Sequence: pos.Sequence, PrevCRC: pos.PrevCRC, Clean: true}
			copy(data[next:], mark.Append(nil, h.DB, h.Generation, uint64(next)))
		}
		Expect(got).To(Equal(data))
	},
	Entry("keeps the last block intact when it holds Restart", int64(0)),
	Entry("writes a clean mark in the last free block", int64(1)),
)
