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
	"path"
	"path/filepath"
	"slices"
	"strings"

	gocmp "github.com/google/go-cmp/cmp"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/x/errors"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

var updateGolden = flag.Bool("update", false, "write the golden files of the plugins")

// ExpectGolden asserts the output of p for each golden case, a folder in dir that has
// an in.oracle file. The name of the folder is the namespace of that schema, and
// out.golden in the folder holds the files that p must generate from it. Each generated
// file starts with a "-- path --" line, in the order of the paths.
//
// With the -update flag, it writes each out.golden instead:
//
//	go tool ginkgo ./plugin/ts/constants -- -update
func ExpectGolden(dir string, p plugin.Plugin) {
	ginkgo.GinkgoHelper()
	cases := os.DirFS(dir)
	inputs := xtestutil.MustSucceed(fs.Glob(cases, "*/in.oracle"))
	gomega.Expect(inputs).ToNot(gomega.BeEmpty(), "no golden case in %s", dir)
	var stale strings.Builder
	for _, input := range inputs {
		name := path.Dir(input)
		source := xtestutil.MustSucceed(fs.ReadFile(cases, input))
		resp := MustGenerate(string(source), name, NewMockFileLoader(), p)
		got := joinFiles(resp.Files)
		output := path.Join(name, "out.golden")
		if *updateGolden {
			gomega.Expect(os.WriteFile(filepath.Join(dir, output), got, 0o644)).
				To(gomega.Succeed())
			continue
		}
		want, err := fs.ReadFile(cases, output)
		if !errors.Is(err, fs.ErrNotExist) {
			gomega.Expect(err).ToNot(gomega.HaveOccurred())
		}
		if !bytes.Equal(want, got) {
			stale.WriteString(output + " (-golden +generated):\n")
			stale.WriteString(gocmp.Diff(string(want), string(got)))
		}
	}
	gomega.Expect(stale.Len()).To(gomega.BeZero(), func() string {
		return "Golden files are stale. Run the specs with -update to write them.\n" +
			stale.String()
	})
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
