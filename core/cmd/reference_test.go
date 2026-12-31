// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cmd_test

import (
	"os"
	"regexp"
	"runtime"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/synnaxlabs/synnax/cmd"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
)

const referencePage = "../../site/docs/src/docs/reference/enterprise/cli-reference.mdx"

var (
	// listedFlag matches the forms that the page lists a flag in: a Field item, a list
	// item, or a table row.
	listedFlag = regexp.MustCompile(`(?m)<Field\.Item name="--([a-z0-9-]+)"` +
		"|^- `--([a-z0-9-]+)` ->|^\\| `--([a-z0-9-]+)`")
	namedFlag = regexp.MustCompile(`(?:^|[^\w-])--([a-z][a-z0-9-]*)`)
)

// otherPlatformFlags returns the service flags that exist only on platforms other than
// goos. The page lists them for every platform.
func otherPlatformFlags(goos string) []string {
	switch goos {
	case "windows":
		return []string{"copy-data"}
	case "linux":
		return []string{"copy-data", "delayed-start", "encrypt", "hold"}
	}
	return []string{"auto-start", "delayed-start"}
}

// compareFlags returns the flags that the page does not name, and the flags that the
// page lists but that are not in flags. A flag named only in prose counts as
// documented, but it is not checked as a listed flag, since prose can name the flags of
// other programs.
func compareFlags(flags set.Set[string], page string) (missing, extra []string) {
	named := make(set.Set[string])
	for _, m := range namedFlag.FindAllStringSubmatch(page, -1) {
		named.Add(m[1])
	}
	for f := range flags {
		if !named.Contains(f) {
			missing = append(missing, f)
		}
	}
	slices.Sort(missing)
	for _, m := range listedFlag.FindAllStringSubmatch(page, -1) {
		f := m[1] + m[2] + m[3]
		if !flags.Contains(f) && !slices.Contains(extra, f) {
			extra = append(extra, f)
		}
	}
	return missing, extra
}

func addCommandFlags(c *cobra.Command, flags set.Set[string]) {
	// Cobra adds the help flag only when the command runs.
	c.InitDefaultHelpFlag()
	visit := func(f *pflag.Flag) {
		if !f.Hidden {
			flags.Add(f.Name)
		}
	}
	c.Flags().VisitAll(visit)
	c.PersistentFlags().VisitAll(visit)
	for _, sub := range c.Commands() {
		if !sub.Hidden {
			addCommandFlags(sub, flags)
		}
	}
}

var _ = Describe("Reference page", func() {
	Describe("compareFlags", func() {
		It("Should return a flag that the page does not name", func() {
			missing, extra := compareFlags(
				set.New("listen", "data"),
				"<Field.Item name=\"--listen\" short=\"-l\">\n",
			)
			Expect(missing).To(Equal([]string{"data"}))
			Expect(extra).To(BeEmpty())
		})

		It("Should count a flag named in prose as documented", func() {
			missing, _ := compareFlags(
				set.New("version"),
				"The `version` command, or `synnax --version`, prints the version.\n",
			)
			Expect(missing).To(BeEmpty())
		})

		It("Should return each listed flag that does not exist", func() {
			missing, extra := compareFlags(
				set.New("file"),
				"<Field.Item name=\"--old\">\n\n"+
					"- `--file` -> the binary.\n"+
					"- `--gone` -> a removed flag.\n\n"+
					"| `--table` | a |\n",
			)
			Expect(missing).To(BeEmpty())
			Expect(extra).To(Equal([]string{"old", "gone", "table"}))
		})

		It("Should not return a flag that the page names only in prose", func() {
			_, extra := compareFlags(
				set.New[string](),
				"A Driver that reads `--api-key` works.\n",
			)
			Expect(extra).To(BeEmpty())
		})
	})

	It("Should name every flag of the synnax command and list no other", func() {
		page := string(MustSucceed(os.ReadFile(referencePage)))
		root := cmd.NewCmd(start.Options{})
		// Cobra adds the completion command only when the root command runs.
		root.InitDefaultCompletionCmd()
		flags := set.New(otherPlatformFlags(runtime.GOOS)...)
		addCommandFlags(root, flags)
		missing, extra := compareFlags(flags, page)
		Expect(missing).To(BeEmpty(), "flags missing from %s", referencePage)
		Expect(extra).To(BeEmpty(), "flags in %s that do not exist", referencePage)
	})
})
