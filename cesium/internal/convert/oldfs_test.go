// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package convert_test

import (
	"io"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/convert"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("OldFS", func() {
	var fs xfs.FS
	BeforeEach(func() { fs = xfs.NewMem() })
	write := func(name string, b []byte) {
		GinkgoHelper()
		Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
	}
	readAll := func(old convert.OldFS) []byte {
		GinkgoHelper()
		f := MustSucceed(old.Open("1.domain", os.O_RDONLY))
		b := MustSucceed(io.ReadAll(io.NewSectionReader(f, 0, 1<<20)))
		Expect(f.Close()).To(Succeed())
		return b
	}

	DescribeTable("Should open and stat the data file, or the file of its "+
		"compaction where the data file is missing", func(files []string, want []byte) {
		for _, name := range files {
			write(name, []byte(name))
		}
		old := convert.OldFS{FS: fs}
		Expect(readAll(old)).To(Equal(want))
		Expect(MustSucceed(old.Stat("1.domain")).Size()).To(Equal(int64(len(want))))
	},
		Entry("the data file", []string{"1.domain"}, []byte("1.domain")),
		Entry("the file of a compaction", []string{"1.domain_temp"},
			[]byte("1.domain_temp")),
		Entry("both", []string{"1.domain", "1.domain_temp"}, []byte("1.domain")),
	)

	It("Should report a data file that is missing under both names", func() {
		old := convert.OldFS{FS: fs}
		named := SatisfyAll(
			MatchError(os.ErrNotExist),
			MatchError(SatisfyAll(
				ContainSubstring("1.domain"),
				Not(ContainSubstring("_temp")),
			)),
		)
		Expect(old.Open("1.domain", os.O_RDONLY)).Error().To(named)
		Expect(old.Stat("1.domain")).Error().To(named)
	})

	DescribeTable("Should remove the file that it opens, and keep the file of a "+
		"compaction beside its data file", func(files, left []string) {
		for _, name := range files {
			write(name, []byte(name))
		}
		Expect(convert.OldFS{FS: fs}.Remove("1.domain")).To(Succeed())
		Expect(fs.List("")).To(HaveLen(len(left)))
		for _, name := range left {
			Expect(fs.Exists(name)).To(BeTrue())
		}
	},
		Entry("the data file", []string{"1.domain"}, nil),
		Entry("the file of a compaction", []string{"1.domain_temp"}, nil),
		Entry("both", []string{"1.domain", "1.domain_temp"}, []string{"1.domain_temp"}),
		Entry("neither", nil, nil),
	)
})
