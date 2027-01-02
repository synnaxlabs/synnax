// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build unix

package telem_test

import (
	"math"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xmath "github.com/synnaxlabs/x/math"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Series of more samples than a uint32 counts", func() {
	// mapped returns a series of n samples. A read-only anonymous mapping takes no
	// memory
	// until a page is read.
	mapped := func(n int) telem.Series {
		GinkgoHelper()
		data := MustSucceed(syscall.Mmap(
			-1,
			0,
			n,
			syscall.PROT_READ,
			syscall.MAP_ANON|syscall.MAP_PRIVATE,
		))
		DeferCleanup(func() { Expect(syscall.Munmap(data)).To(Succeed()) })
		return telem.Series{DataType: telem.Uint8T, Data: data}
	}

	It("Should panic in AlignmentBounds", func() {
		s := mapped(math.MaxUint32 + 1)
		Expect(
			func() { s.AlignmentBounds() },
		).To(PanicWith(MatchError(xmath.ErrOverflow)))
	})

	It("Should return the last of the most samples that fit", func() {
		s := mapped(math.MaxUint32 + 1)
		Expect(s.Last().Alignment).To(Equal(telem.NewAlignment(0, math.MaxUint32)))
	})

	It("Should panic in Last", func() {
		s := mapped(math.MaxUint32 + 2)
		Expect(func() { s.Last() }).To(PanicWith(MatchError(xmath.ErrOverflow)))
	})

	It("Should panic in ReduceCut", func() {
		s := mapped(math.MaxUint32 + 2)
		// Decimation reads only the first sample of each full group.
		Expect(
			func() { s.ReduceCut(telem.AggregationDecimate, 1<<31) },
		).To(PanicWith(MatchError(xmath.ErrOverflow)))
	})
})
