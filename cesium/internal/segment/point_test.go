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
	"io"
	"os"
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Point", func() {
	var (
		fs     xfs.FS
		budget *segment.Budget
	)
	BeforeEach(func() {
		fs = xfs.NewMem()
		budget = MustSucceed(segment.NewBudget(4, 4, goExec))
	})
	open := func(c segment.Config, name string) (*segment.Handle, *segment.Writer) {
		GinkgoHelper()
		h := MustSucceed(budget.CreateHeld(fs, name))
		return h, MustSucceed(segment.NewWriter(h, c))
	}
	read := func(name string) []byte {
		GinkgoHelper()
		f := MustSucceed(fs.Open(name, os.O_RDONLY))
		defer func() { Expect(f.Close()).To(Succeed()) }()
		return MustSucceed(io.ReadAll(f))
	}
	fixed := pattern(3*segment.BlockSize + 40)
	variable, starts := samples(
		10,
		3*segment.BlockSize,
		7,
		segment.BlockSize-40,
		5,
		600,
		2*segment.BlockSize,
	)

	DescribeTable(
		"Should commit to a point what a writer of the bytes before it commits, and "+
			"write on from there as a writer that never stopped",
		func(c segment.Config, stream []byte, cut int64) {
			h, w := open(c, "point.seg")
			Expect(w.Write(stream)).To(Succeed())
			p := MustSucceed(w.PointAt(cut))
			prefixH, prefix := open(c, "prefix.seg")
			Expect(prefix.Write(stream[:cut])).To(Succeed())
			length, crc := prefix.Commit()
			Expect(prefixH.Close()).To(Succeed())
			Expect(p.Length).To(Equal(length))
			Expect(p.TailCRC).To(Equal(crc))
			w.CommitTo(p)
			w.PutBack()
			Expect(w.Len()).To(Equal(cut))
			Expect(w.Write(stream[cut:])).To(Succeed())
			committed, _ := w.Commit()
			Expect(committed).To(Equal(uint32(len(stream))))
			Expect(h.Close()).To(Succeed())
			wholeH, whole := open(c, "whole.seg")
			Expect(whole.Write(stream)).To(Succeed())
			whole.Commit()
			Expect(wholeH.Close()).To(Succeed())
			Expect(read("point.seg")).To(Equal(read("whole.seg")))
		},
		Entry("fixed density, at the start", cfg, fixed, int64(0)),
		Entry("fixed density, inside a block", cfg, fixed, int64(4000)),
		Entry("fixed density, at a block edge", cfg, fixed, int64(segment.BlockSize)),
		Entry("fixed density, at the end", cfg, fixed, int64(len(fixed))),
		Entry("variable density, after a short sample", varCfg, variable, starts[1]),
		Entry(
			"variable density, after a sample that spans blocks with no start",
			varCfg,
			variable,
			starts[2],
		),
		Entry(
			"variable density, after a block whose first start has samples before it",
			varCfg,
			variable,
			starts[5],
		),
	)

	It("Should refuse a point outside the uncommitted bytes", func() {
		h, w := open(cfg, "point.seg")
		Expect(w.Write(fixed)).To(Succeed())
		p := MustSucceed(w.PointAt(100))
		w.CommitTo(p)
		Expect(w.PointAt(99)).Error().To(MatchError(validate.ErrValidation))
		Expect(w.PointAt(int64(len(fixed)) + 1)).Error().
			To(MatchError(validate.ErrValidation))
		Expect(h.Close()).To(Succeed())
	})

	DescribeTable(
		"Should return the stream length after the variable-density samples from a start",
		func(from, n int) {
			h, w := open(varCfg, "after.seg")
			Expect(w.Write(variable)).To(Succeed())
			want := int64(len(variable))
			if from+n < len(starts) {
				want = starts[from+n]
			}
			Expect(w.After(starts[from], uint32(n))).To(Equal(want))
			Expect(h.Close()).To(Succeed())
		},
		Entry("no samples", 2, 0),
		Entry("one short sample", 0, 1),
		Entry("a sample that spans blocks", 1, 1),
		Entry("samples across several blocks", 1, 4),
		Entry("each sample to the end", 0, 7),
	)

	DescribeTable(
		"Should read the stream back into one buffer across calls",
		func(c segment.Config, stream []byte, read func(*segment.Writer) error) {
			h, w := open(c, "reuse.seg")
			Expect(w.Write(stream)).To(Succeed())
			Expect(read(w)).To(Succeed())
			var (
				before, after runtime.MemStats
				err           error
			)
			runtime.ReadMemStats(&before)
			for range 10 {
				err = errors.Join(err, read(w))
			}
			runtime.ReadMemStats(&after)
			Expect(err).ToNot(HaveOccurred())
			Expect(after.TotalAlloc - before.TotalAlloc).
				To(BeNumerically("<", segment.BlockSize))
			Expect(h.Close()).To(Succeed())
		},
		Entry(
			"for a point of fixed density",
			cfg,
			fixed,
			func(w *segment.Writer) error {
				_, err := w.PointAt(2*segment.BlockSize - 40)
				return err
			},
		),
		Entry(
			"for a point of variable density past a block with a start",
			varCfg,
			variable,
			func(w *segment.Writer) error {
				_, err := w.PointAt(starts[5])
				return err
			},
		),
		Entry(
			"for the end of variable-density samples",
			varCfg,
			variable,
			func(w *segment.Writer) error {
				_, err := w.After(starts[1], 4)
				return err
			},
		),
	)

	DescribeTable(
		"Should read back the written bytes past the last commit, across the trailers "+
			"between blocks",
		func(c segment.Config, stream []byte, cut int64) {
			h, w := open(c, "uncommitted.seg")
			Expect(w.Write(stream)).To(Succeed())
			w.CommitTo(MustSucceed(w.PointAt(cut)))
			buf := make([]byte, 0, 8)
			Expect(w.Uncommitted(buf)).To(Equal(stream[cut:]))
			Expect(h.Close()).To(Succeed())
		},
		Entry("fixed density, from the start", cfg, fixed, int64(0)),
		Entry("fixed density, from inside a block", cfg, fixed, int64(4000)),
		Entry(
			"fixed density, with nothing past the commit",
			cfg,
			fixed,
			int64(len(fixed)),
		),
		Entry("variable density, from a later sample", varCfg, variable, starts[2]),
	)
})
