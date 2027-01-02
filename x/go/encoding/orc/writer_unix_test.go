// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build unix

package orc_test

import (
	"math"
	"syscall"
	"unsafe"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/encoding/orc"
	xmath "github.com/synnaxlabs/x/math"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Writer values over 4 GiB", func() {
	var data []byte
	BeforeEach(func() {
		// A read-only anonymous mapping takes no memory until a page is read.
		data = MustSucceed(syscall.Mmap(
			-1,
			0,
			math.MaxUint32+1,
			syscall.PROT_READ,
			syscall.MAP_ANON|syscall.MAP_PRIVATE,
		))
		DeferCleanup(func() { Expect(syscall.Munmap(data)).To(Succeed()) })
	})

	It("Should panic in String", func() {
		w := orc.NewWriter(0)
		Expect(
			func() { w.String(unsafe.String(unsafe.SliceData(data), len(data))) },
		).To(PanicWith(MatchError(xmath.ErrOverflow)))
	})

	It("Should panic in WriteWithLen", func() {
		w := orc.NewWriter(0)
		Expect(
			func() { w.WriteWithLen(data) },
		).To(PanicWith(MatchError(xmath.ErrOverflow)))
	})
})
