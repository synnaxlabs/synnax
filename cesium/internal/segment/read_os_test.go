// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package segment_test

import (
	"math/rand/v2"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/segment"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ReadStored on an OS file", func() {
	DescribeTable(
		"reads the stream bytes past the trailers",
		func(trailer int, variable bool) {
			const blocks = 40
			stream := make([]byte, blocks*segment.BlockSize)
			r := rand.New(rand.NewPCG(1, 2))
			for i := range stream {
				stream[i] = byte(r.Uint32())
			}
			var file []byte
			for b := range blocks {
				file = append(
					file,
					stream[b*segment.BlockSize:(b+1)*segment.BlockSize]...)
				file = append(file, make([]byte, trailer)...)
				for i := len(file) - trailer; i < len(file); i++ {
					file[i] = 0xEE
				}
			}
			name := filepath.Join(GinkgoT().TempDir(), "s.seg")
			Expect(os.WriteFile(name, file, 0o600)).To(Succeed())
			f := MustSucceed(os.Open(name))
			DeferCleanup(f.Close)
			com := segment.Committed{
				Config: segment.Config{
					ID:       1,
					DataType: 1,
					Version:  1,
					Variable: variable,
				},
				Length: int64(len(stream)),
			}
			for range 2000 {
				off := r.Int64N(int64(len(stream)))
				n := 1 + r.IntN(int(min(int64(len(stream))-off, 3*segment.BlockSize)))
				p := make([]byte, n)
				Expect(com.ReadStored(f, p, off)).To(Succeed())
				Expect(p).To(Equal(stream[off : off+int64(n)]))
			}
		},
		Entry("fixed", 4, false),
		Entry("variable", 16, true),
	)
})
