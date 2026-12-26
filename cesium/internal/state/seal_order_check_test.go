// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the Seals of SealReclaimable", func() {
	It("Should come in rising order of segment, one for each emptied segment", func() {
		const count = 32
		a := &appended{}
		h := head(100, 10)
		keys := []uint32{5}
		var (
			cuts []log.Record
			want []uint64
		)
		for i := range uint32(count) {
			// Segments and keys rise in opposite directions.
			key, id := 10+i, uint64(50-i)
			keys = append(keys, key)
			h.Channels = append(h.Channels, state.NewChannel(key, state.Segment{
				ID: id, Clock: 5, Version: 1, DataType: 4, Length: 4, TailCRC: 8,
				Pointers: state.NewPointers(pointer(1, 0, 10, 10, 0, 4, 1)),
			}))
			cuts = append(cuts, &log.Tombstone{Key: key, Start: 10, End: 20})
			want = append(want, uint64(50-count+1)+uint64(i))
		}
		s := MustSucceed(state.Open(rewriting(a), h))
		a.s, a.seq = s, h.Sequence
		run(s)
		w := MustSucceed(
			s.OpenWriter(context.Background(), clockWriter(20, false, keys...)),
		)
		Expect(a.durable(cuts)).To(Succeed())
		Expect(s.Settle()).To(Succeed())
		Expect(s.Err()).To(Succeed())
		seals, kept := MustSucceed2(w.SealReclaimable(nil))
		Expect(kept).To(BeEmpty())
		got := make([]uint64, 0, len(seals))
		for _, seal := range seals {
			got = append(got, seal.Segment)
		}
		// The writer that logs the Seals finds each one by a binary search.
		Expect(got).To(Equal(want))
	})
})
