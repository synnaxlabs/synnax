// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package crash_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/crash"
)

const (
	// checkedSize is the block that checkedLog checks as a whole: two disk blocks.
	checkedSize = 2 * blockSize
	// recordSize is the size of one record of checkedLog, two to a disk block.
	recordSize = blockSize / 2
)

// checkedLog is an engine that appends each commit as a record of recordSize bytes and
// syncs it. On recovery, it drops each checked block that holds a disk block of zeros,
// and each block after it, and ends at a record that no write reached.
type checkedLog struct{ f xfs.File }

func openCheckedLog(_ context.Context, fs xfs.FS) (crash.Engine, error) {
	f, err := fs.Open("log", os.O_CREATE|os.O_RDWR)
	if err != nil {
		return nil, err
	}
	if err = fs.SyncDir(""); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return &checkedLog{f: f}, nil
}

func (l *checkedLog) Commit(
	_ context.Context,
	r crash.Record,
	_ crash.Ack,
) (crash.Ack, error) {
	info, err := l.f.Stat()
	if err != nil {
		return 0, err
	}
	rec := bytes.Repeat([]byte{filler}, recordSize)
	binary.LittleEndian.PutUint64(rec, r.ID)
	binary.LittleEndian.PutUint32(rec[8:], uint32(len(r.Payload)))
	copy(rec[12:], r.Payload)
	if _, err = l.f.WriteAt(rec, info.Size()); err != nil {
		return 0, err
	}
	return crash.Durable, l.f.Sync()
}

func (l *checkedLog) Recovered(context.Context) ([]crash.Record, error) {
	info, err := l.f.Stat()
	if err != nil {
		return nil, err
	}
	data := make([]byte, info.Size())
	if n, err := l.f.ReadAt(data, 0); err != nil &&
		(!errors.Is(err, io.EOF) || n < len(data)) {
		return nil, err
	}
	zero := make([]byte, blockSize)
	var records []crash.Record
	for at := int64(0); at < int64(len(data)); at += checkedSize {
		block := data[at:min(at+checkedSize, int64(len(data)))]
		for d := 0; d+blockSize <= len(block); d += blockSize {
			if bytes.Equal(block[d:d+blockSize], zero) {
				return records, nil
			}
		}
		for r := 0; r+recordSize <= len(block); r += recordSize {
			id := binary.LittleEndian.Uint64(block[r:])
			size := binary.LittleEndian.Uint32(block[r+8:])
			// A record that no write reached ends the log.
			if id == 0 || size > recordSize-12 {
				return records, nil
			}
			records = append(records, crash.Record{
				ID:      id,
				Payload: bytes.Clone(block[r+12 : r+12+int(size)]),
			})
		}
	}
	return records, nil
}

func (l *checkedLog) Close(context.Context) error { return l.f.Close() }

var _ = Describe("Loss start check", func() {
	DescribeTable("Should let NewCorruption take the commits from the start of the "+
		"block that the engine checks as a whole",
		func(
			ctx SpecContext,
			lossStart func(string, int64) int64,
			m types.GomegaMatcher,
		) {
			Expect(violation(ctx, crash.Config{
				Open:      openCheckedLog,
				Commits:   8,
				Stride:    1,
				Profile:   crash.NewCorruption,
				LossStart: lossStart,
			})).To(m)
		},
		Entry(
			"with the start of each checked block",
			func(_ string, at int64) int64 { return at / checkedSize * checkedSize },
			Succeed(),
		),
		// A stale second half takes the records that the Syncs of the first half made
		// durable.
		Entry(
			"with no loss start",
			nil,
			MatchError(ContainSubstring("R1 broken")),
		),
	)
})
