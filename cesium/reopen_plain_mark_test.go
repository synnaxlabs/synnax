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
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const plainOffset = log.FramesStart + log.BlockSize

var _ = Describe("Clean pointer log recovery", func() {
	It("syncs a linked plain mark before Open returns without advancing the head",
		func(ctx SpecContext) {
			root := xfs.NewMem()
			opts := []cesium.Option{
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
			db := MustBeOK(log.HeaderDB(before))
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
			// The last write at the place of the mark, and whether a sync followed it.
			var (
				last   []byte
				synced bool
			)
			fs := Intercept(root)
			fs.Add(func(c *Call) bool {
				return c.Path == "db/"+log.Name(1) &&
					(c.Op == OpWriteAt || c.Op == OpSync)
			}, func(c *Call, next func() error) error {
				err := next()
				if c.Op == OpSync {
					synced = err == nil && last != nil
				} else if c.Offset == plainOffset {
					last, synced = bytes.Clone(c.Data), false
				}
				return err
			})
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
			Expect(last).To(Equal(mark))
			Expect(synced).To(BeTrue())
		},
	)
})
