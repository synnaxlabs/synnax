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
	"bytes"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const plainOffset = log.FramesStart + log.BlockSize

type plainMarkFS struct {
	xfs.FS
	mark   []byte
	synced *bool
}

func (f plainMarkFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS = sub
	return f, nil
}

func (f plainMarkFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || name != log.Name(1) {
		return file, err
	}
	return &plainMarkFile{File: file, fs: f}, nil
}

type plainMarkFile struct {
	xfs.File
	fs      plainMarkFS
	written bool
}

func (f *plainMarkFile) WriteAt(b []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(b, off)
	if off == plainOffset {
		f.written = err == nil && n == len(b) && bytes.Equal(b, f.fs.mark)
		*f.fs.synced = false
	}
	return n, err
}

func (f *plainMarkFile) Sync() error {
	err := f.File.Sync()
	if err == nil && f.written {
		*f.fs.synced = true
	}
	return err
}

var _ = Describe("Clean pointer log recovery", func() {
	It("syncs a linked plain mark before Open returns without advancing the head",
		func(ctx SpecContext) {
			root := xfs.NewMem()
			opts := []cesium.Option{
				cesium.WithPointerLog(),
				cesium.WithLogDeleteReserve(log.MinDeleteReserve),
				cesium.WithLogFileSize(
					telem.Size(log.MinFileSizeAt(log.MinDeleteReserve)),
				),
			}
			first := MustSucceed(
				cesium.Open(
					ctx,
					"db",
					append(
						opts,
						cesium.WithFS(root),
						heldIdentity(MustSucceed(root.Sub("db"))),
					)...,
				),
			)
			Expect(first.Close(ctx)).To(Succeed())

			dir := MustSucceed(root.Sub("db"))
			head := MustSucceed(xfs.ReadFile(dir, checkpoint.Name(1)))
			before := MustSucceed(xfs.ReadFile(dir, log.Name(1)))
			db := MustBeOk(log.HeaderDB(before))
			header := MustSucceed(log.DecodeHeader(before, db, 1, 0))
			clean := MustSucceed(log.DecodeFrame(
				before[log.FramesStart:], db, 1, log.FramesStart,
			))
			Expect(clean.Clean).To(BeTrue())
			Expect(clean.Count).To(BeZero())
			Expect(clean.Sequence).To(Equal(header.Sequence))
			Expect(clean.PrevCRC).To(Equal(header.CRC()))

			plain := log.Frame{Sequence: clean.Sequence, PrevCRC: clean.CRC}
			mark := plain.Append(nil, db, 1, plainOffset)
			end := plainOffset + len(mark)
			Expect(before[plainOffset:end]).To(Equal(make([]byte, len(mark))))
			var synced bool
			fs := plainMarkFS{FS: root, mark: mark, synced: &synced}
			MustOpenContext(
				cesium.Open(
					ctx,
					"db",
					append(
						opts,
						cesium.WithFS(fs),
						heldIdentity(MustSucceed(fs.Sub("db"))),
					)...,
				),
			)

			after := MustSucceed(xfs.ReadFile(dir, log.Name(1)))
			Expect(after).To(HaveLen(len(before)))
			Expect(after[:plainOffset]).To(Equal(before[:plainOffset]))
			Expect(after[end:]).To(Equal(before[end:]))
			Expect(MustSucceed(xfs.ReadFile(dir, checkpoint.Name(1)))).To(Equal(head))
			Expect(MustSucceed(dir.Exists(checkpoint.Name(2)))).To(BeFalse())
			Expect(after[plainOffset:end]).To(Equal(mark))
			Expect(synced).To(BeTrue())
		},
	)
})
