// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build linux && !race

package codec_test

import (
	"io"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// Each spec encodes a 4 GiB frame. Linux reads an untouched mapped page for free, and
// the race detector would shadow each page.
// Each frame also holds a series of key 7 that passes the length field on its own, so
// the encode fails at the length check before its buffer grows. The error names key 7
// only when the encoder keeps the series of key 6 apart.
var _ = Describe("Frames over 4 GiB", func() {
	// failsOnlyOnKey7 asserts that err is the length error of key 7.
	failsOnlyOnKey7 := func(err error) {
		GinkgoHelper()
		Expect(err).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("series of channel 7 holds")),
		))
	}

	It(
		"Should keep apart two adjacent series of one key that each fit the length field",
		func(ctx SpecContext) {
			const half = 1 << 31
			// A read-only anonymous mapping takes no memory until a page is read.
			data := MustSucceed(syscall.Mmap(
				-1,
				0,
				2*half,
				syscall.PROT_READ,
				syscall.MAP_ANON|syscall.MAP_PRIVATE,
			))
			DeferCleanup(func() { Expect(syscall.Munmap(data)).To(Succeed()) })
			c := codec.NewStatic(
				channel.Keys{6, 7},
				[]telem.DataType{telem.Uint8T, telem.Uint8T},
			)
			// Each series holds 2^31 samples. Their alignments are contiguous, but one
			// series of 2^32 samples passes the length field, so the encoder keeps them
			// apart.
			failsOnlyOnKey7(c.EncodeStream(ctx, io.Discard, multi(
				keyed{6, telem.Series{
					DataType: telem.Uint8T,
					Data:     data[:half],
					Clock:    9,
				}},
				keyed{6, telem.Series{
					DataType:  telem.Uint8T,
					Data:      data[half:],
					Alignment: half,
					Clock:     9,
				}},
				keyed{7, telem.Series{DataType: telem.Uint8T, Data: data}},
			)))
		},
	)

	It(
		"Should split a run of series of one key whose pairs fit the length field "+
			"and whose sum does not",
		func(ctx SpecContext) {
			const size = 1<<32 + 1
			data := MustSucceed(syscall.Mmap(
				-1,
				0,
				size,
				syscall.PROT_READ,
				syscall.MAP_ANON|syscall.MAP_PRIVATE,
			))
			DeferCleanup(func() { Expect(syscall.Munmap(data)).To(Succeed()) })
			c := codec.NewStatic(
				channel.Keys{6, 7},
				[]telem.DataType{telem.Uint8T, telem.Uint8T},
			)
			series := func(lo, hi int) telem.Series {
				return telem.Series{
					DataType:  telem.Uint8T,
					Data:      data[lo:hi],
					Alignment: telem.Alignment(lo),
					Clock:     9,
				}
			}
			failsOnlyOnKey7(c.EncodeStream(ctx, io.Discard, multi(
				keyed{6, series(0, 2)},
				keyed{6, series(2, 4)},
				keyed{6, series(4, size)},
				keyed{7, telem.Series{DataType: telem.Uint8T, Data: data}},
			)))
		},
	)
})
