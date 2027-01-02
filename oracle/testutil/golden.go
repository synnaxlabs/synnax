// Copyright 2027 Synnax Labs, Inc.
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

// GoldenCases returns a table entry for each golden case, a folder in dir that has an
// in.oracle file. The parameter of the entry is the path of the folder. When dir has no
// case, the one entry is dir itself, so ExpectGolden fails.
func GoldenCases(dir string) []ginkgo.TableEntry {
	inputs := lo.Must(fs.Glob(os.DirFS(dir), "*/"+goldenInput))
	if len(inputs) == 0 {
		return []ginkgo.TableEntry{ginkgo.Entry("no golden case", dir)}
	}
	return lo.Map(inputs, func(input string, _ int) ginkgo.TableEntry {
		name := path.Dir(input)
		return ginkgo.Entry(name, filepath.Join(dir, name))
	})
}

// ExpectGolden asserts that p generates the files in out.golden of dir from the schema
// in in.oracle of dir. The name of dir is the namespace of the schema, which can import
// each other .oracle file below dir: x/filter.oracle as "schemas/x/filter". Each
// generated file starts with a "-- path --" line, in the order of the paths. A
// generated .go file must parse, also with the -update flag.
//
// With the -update flag, it writes out.golden instead:
//
//	go tool ginkgo ./plugin/ts/constants -- -update
func ExpectGolden(dir string, p plugin.Plugin) {
	ginkgo.GinkgoHelper()
	files := os.DirFS(dir)
	source := xtestutil.MustSucceed(fs.ReadFile(files, goldenInput))
	resp := MustGenerate(string(source), filepath.Base(dir), goldenImports(files), p)
	for _, f := range resp.Files {
		if path.Ext(f.Path) == ".go" {
			ExpectContent(resp, f.Path).ToBeValidGoSource()
		}
	}
	got := joinFiles(resp.Files)
	output := filepath.Join(dir, goldenOutput)
	if *updateGolden {
		gomega.Expect(os.WriteFile(output, got, 0o644)).To(gomega.Succeed())
		return
	}
	want, err := fs.ReadFile(files, goldenOutput)
	if !errors.Is(err, fs.ErrNotExist) {
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
	}
	gomega.Expect(bytes.Equal(want, got)).To(gomega.BeTrue(), func() string {
		return output + " is stale. Run the specs with -update to write it.\n" +
			"(-golden +generated):\n" + gocmp.Diff(string(want), string(got))
	})
}

// goldenImports returns a loader of the schemas that in.oracle of files can import.
func goldenImports(files fs.FS) *MockFileLoader {
	ginkgo.GinkgoHelper()
	loader := NewMockFileLoader()
	gomega.Expect(fs.WalkDir(files, ".", func(
		name string, _ fs.DirEntry, err error,
	) error {
		if err != nil || name == goldenInput || !strings.HasSuffix(name, ".oracle") {
			return err
		}
		schema, err := fs.ReadFile(files, name)
		loader.Add("schemas/"+name, string(schema))
		return err
	})).To(gomega.Succeed())
	return loader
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
