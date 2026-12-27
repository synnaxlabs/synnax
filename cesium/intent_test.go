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
	"hash/crc32"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// oldIntentBatch returns the batch of the delete intents of the old layout at off that
// deletes keys: the count of its records, then a CRC32C of off and its records, then
// each key with zero flags.
func oldIntentBatch(off int, keys ...cesium.ChannelKey) []byte {
	records := make([]byte, 0, 8*len(keys))
	for _, k := range keys {
		records = binary.LittleEndian.AppendUint32(records, k)
		records = binary.LittleEndian.AppendUint32(records, 0)
	}
	table := crc32.MakeTable(crc32.Castagnoli)
	sum := crc32.Update(0, table, binary.LittleEndian.AppendUint64(nil, uint64(off)))
	b := binary.LittleEndian.AppendUint32(nil, uint32(len(keys)))
	b = binary.LittleEndian.AppendUint32(b, crc32.Update(sum, table, records))
	return append(b, records...)
}

var _ = Describe("Delete intents of a converted old root", func() {
	var (
		disk fs.FS
		errs chan error
	)
	BeforeEach(func() {
		disk = fs.NewMem()
		errs = make(chan error, 10)
	})
	// root writes an old root to disk with an index channel of one sample for each of
	// keys, and intents as its delete intents.
	root := func(intents []byte, keys ...cesium.ChannelKey) {
		GinkgoHelper()
		for _, k := range keys {
			Expect(oldlayout.Write(disk, oldKey(
				oldlayout.Channel{
					DataType: telem.TimestampT,
					Key:      k,
					Index:    k,
					IsIndex:  true,
				},
				telem.SecondTS.Range(telem.SecondTS+1),
				telem.NewSeriesSecondsTSV(1),
			))).To(Succeed())
		}
		f := MustSucceed(disk.Open("delete-intents", os.O_CREATE|os.O_RDWR))
		MustSucceed(f.Write(intents))
		Expect(f.Close()).To(Succeed())
	}
	// stored matches the StoredKey of key when the DB holds it and no delete of it
	// runs.
	stored := func(key cesium.ChannelKey) types.GomegaMatcher {
		return SatisfyAll(HaveField("Key", key), HaveField("Deleted", false))
	}
	open := func(ctx SpecContext, on fs.FS) *cesium.DB {
		GinkgoHelper()
		return mustOpenDBOnFS(
			ctx,
			on,
			cesium.WithErrorHandler(func(err error) { errs <- err }),
		)
	}

	It("Should keep the intents before a torn last batch", func(ctx SpecContext) {
		deleted, kept := GenerateChannelKey(), GenerateChannelKey()
		root(append(oldIntentBatch(0, deleted), 9, 9, 9), deleted, kept)
		db := open(ctx, disk)
		Expect(db.Keys()).ToNot(ContainElement(stored(deleted)))
		Expect(db.Keys()).To(ContainElement(stored(kept)))
		Eventually(disk.Exists).
			WithArguments(channelKeyToPath(deleted)).
			Should(BeFalse())
		Expect(errs).ToNot(Receive())
	})

	It("Should convert a root whose intent names a key with no directory", func(
		ctx SpecContext,
	) {
		gone, kept := GenerateChannelKey(), GenerateChannelKey()
		root(oldIntentBatch(0, gone), kept)
		db := open(ctx, disk)
		Expect(db.Keys()).ToNot(ContainElement(stored(gone)))
		Expect(db.Keys()).To(ContainElement(stored(kept)))
		Expect(errs).ToNot(Receive())
	})

	DescribeTable("Should report a damaged batch before an intact one, and keep its "+
		"channel and the intents after it", func(ctx SpecContext, off int, bad []byte) {
		damaged, intact := GenerateChannelKey(), GenerateChannelKey()
		first := oldIntentBatch(0, damaged)
		copy(first[off:], bad)
		root(append(first, oldIntentBatch(len(first), intact)...), damaged, intact)
		db := open(ctx, disk)
		Eventually(errs).Should(Receive(SatisfyAll(
			MatchError(cesium.ErrDeletesDamaged),
			MatchError(ContainSubstring(
				"1 damaged batches of the delete intents come before an intact one",
			)),
		)))
		Expect(db.Keys()).To(ContainElement(stored(damaged)))
		frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, damaged))
		Expect(frame.Get(damaged).Series[0].Data).
			To(Equal(telem.NewSeriesSecondsTSV(1).Data))
		Expect(db.Keys()).ToNot(ContainElement(stored(intact)))
		Eventually(disk.Exists).
			WithArguments(channelKeyToPath(intact)).
			Should(BeFalse())
	},
		Entry("a count past the bytes", 0, []byte{0xFF, 0xFF, 0xFF, 0x7F}),
		Entry("a zero count", 0, []byte{0, 0, 0, 0}),
		Entry("a zero checksum", 4, []byte{0, 0, 0, 0}),
	)

	It("Should read the intents again after a bad read, so the read loses none",
		func(ctx SpecContext) {
			first, second := GenerateChannelKey(), GenerateChannelKey()
			b := oldIntentBatch(0, first)
			root(append(b, oldIntentBatch(len(b), second)...), first, second)
			on := fstestutil.Intercept(disk)
			flipReads(on, at("delete-intents", fstestutil.OpReadAt), 1)
			db := open(ctx, on)
			for _, key := range []cesium.ChannelKey{first, second} {
				Expect(db.Keys()).ToNot(ContainElement(stored(key)))
			}
			Expect(errs).ToNot(Receive())
		})
})
