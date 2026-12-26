// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package oldlayout_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// virtualMeta is meta.json of a virtual channel as v0.62.0 writes it: meta.Create
// encodes the channel through a tmp file and a rename, and the virtual DB writes no
// other file in the directory.
const virtualMeta = `{"name":"virtual","data_type":"string","key":8,"index":0,` +
	`"is_index":false,"virtual":true,"concurrency":0,"version":3}`

var virtualChannel = oldlayout.Channel{
	Name:     "virtual",
	DataType: telem.StringT,
	Key:      8,
	Virtual:  true,
	Version:  3,
}

var _ = Describe("Check: the old layout against v0.62.0", func() {
	It("Should read a root of v0.62.0 that holds a virtual channel, whose directory "+
		"holds only meta.json", func() {
		mem := xfs.NewMem()
		keys := MustSucceed(oldlayout.Read(fixture("three-samples")))
		Expect(oldlayout.Write(mem, keys...)).To(Succeed())
		sub := MustSucceed(mem.Sub("8"))
		Expect(xfs.WriteFile(sub, "meta.json", []byte(virtualMeta))).To(Succeed())
		got := MustSucceed(oldlayout.Read(mem))
		Expect(got).To(HaveLen(3))
		Expect(got[2].Channel).To(Equal(virtualChannel))
		Expect(got[2].Pointers).To(BeEmpty())
		Expect(got[2].Files).To(BeEmpty())
		Expect(got[2].Leftovers).To(BeEmpty())
	})

	It("Should read the empty counter.domain of a channel with no data file, as "+
		"v0.62.0 opens it with a count of zero", func() {
		mem := xfs.NewMem()
		keys := MustSucceed(oldlayout.Read(fixture("three-samples")))
		Expect(oldlayout.Write(mem, keys...)).To(Succeed())
		sub := MustSucceed(mem.Sub("4"))
		Expect(xfs.WriteFile(sub, "meta.json", []byte(
			`{"name":"empty","data_type":"int64","key":4,"index":1,`+
				`"is_index":false,"virtual":false,"concurrency":0,"version":3}`,
		))).To(Succeed())
		Expect(xfs.WriteFile(sub, "counter.domain", nil)).To(Succeed())
		Expect(xfs.WriteFile(sub, "index.domain", nil)).To(Succeed())
		got := MustSucceed(oldlayout.Read(mem))
		Expect(got).To(HaveLen(3))
		Expect(got[2].Counter).To(BeZero())
		Expect(got[2].Pointers).To(BeEmpty())
		again := xfs.NewMem()
		Expect(oldlayout.Write(again, got...)).To(Succeed())
		Expect(files(again)).To(Equal(files(mem)))
	})

	It("Should write a virtual channel as v0.62.0 does, with only meta.json", func() {
		mem := xfs.NewMem()
		Expect(oldlayout.Write(mem, oldlayout.Key{Channel: virtualChannel})).
			To(Succeed())
		Expect(files(mem)).To(Equal(map[string][]byte{
			"8/meta.json": []byte(virtualMeta),
		}))
	})
})
