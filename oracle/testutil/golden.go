// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"bytes"
	"cmp"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	gocmp "github.com/google/go-cmp/cmp"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/x/errors"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

var updateGolden = flag.Bool("update", false, "write the golden files of the plugins")

const (
	goldenInput  = "in.oracle"
	goldenOutput = "out.golden"
)

// DescribeGolden adds one spec for each folder testdata/<case> of the package under
// test that has an in.oracle file. The spec calls ExpectGolden with the folder. To
// write the golden files of a package, run its specs with the -update flag:
//
//	go tool ginkgo ./plugin/ts/constants -- -update
func DescribeGolden(p plugin.Plugin) {
	ginkgo.GinkgoHelper()
	inputs := lo.Must(filepath.Glob(filepath.Join("testdata", "*", goldenInput)))
	ginkgo.Describe("Golden files", func() {
		if len(inputs) == 0 {
			ginkgo.It("Should have a golden case", func() {
				ginkgo.Fail("no testdata/<case>/" + goldenInput + " in this package")
			})
		}
		for _, input := range inputs {
			dir := filepath.Dir(input)
			ginkgo.It("Should generate the output of "+filepath.Base(dir), func() {
				ExpectGolden(dir, p)
			})
		}
	})
}

// ExpectGolden asserts that p generates the files in out.golden of dir from the schema
// in.oracle of dir. The name of dir is the namespace of the schema. Each generated file
// starts with a "-- path --" line, in the order of the paths. With the -update flag, it
// writes out.golden instead.
func ExpectGolden(dir string, p plugin.Plugin) {
	ginkgo.GinkgoHelper()
	source := xtestutil.MustSucceed(os.ReadFile(filepath.Join(dir, goldenInput)))
	resp := MustGenerate(string(source), filepath.Base(dir), NewMockFileLoader(), p)
	got := joinFiles(resp.Files)
	path := filepath.Join(dir, goldenOutput)
	if *updateGolden {
		gomega.Expect(os.WriteFile(path, got, 0o644)).To(gomega.Succeed())
		return
	}
	want, err := os.ReadFile(path)
	if !errors.Is(err, fs.ErrNotExist) {
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
	}
	gomega.Expect(bytes.Equal(want, got)).To(gomega.BeTrueBecause(
		"%s is stale. Run the specs with -update to write it (-golden +generated):\n%s",
		path, gocmp.Diff(string(want), string(got)),
	))
}

func joinFiles(files []plugin.File) []byte {
	files = slices.SortedFunc(slices.Values(files), func(a, b plugin.File) int {
		return cmp.Compare(a.Path, b.Path)
	})
	var b bytes.Buffer
	for _, f := range files {
		b.WriteString("-- " + f.Path + " --\n")
		b.Write(f.Content)
		if !bytes.HasSuffix(f.Content, []byte("\n")) {
			b.WriteByte('\n')
		}
	}
	return b.Bytes()
}
