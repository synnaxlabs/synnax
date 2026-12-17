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

// otherPlatformFlags returns the service install flags that exist only on platforms
// other than goos. The page lists them for every platform.
func otherPlatformFlags(goos string) []string {
	switch goos {
	case "windows":
		return nil
	case "linux":
		return []string{"delayed-start"}
	}
	return []string{"auto-start", "delayed-start"}
}

// compareFlags returns the flags that the page does not name, and the flags that the
// page lists but that are not in flags. A flag named only in prose counts as
// documented, but it is not checked as a listed flag, since prose can name the flags of
// other programs.
func compareFlags(flags []string, page string) (missing, extra []string) {
	named := make(map[string]bool)
	for _, m := range namedFlag.FindAllStringSubmatch(page, -1) {
		named[m[1]] = true
	}
	for _, f := range flags {
		if !named[f] && !slices.Contains(missing, f) {
			missing = append(missing, f)
		}
	}
	for _, m := range listedFlag.FindAllStringSubmatch(page, -1) {
		f := m[1] + m[2] + m[3]
		if !slices.Contains(flags, f) && !slices.Contains(extra, f) {
			extra = append(extra, f)
		}
	}
	return missing, extra
}

func commandFlags(c *cobra.Command) []string {
	var flags []string
	visit := func(f *pflag.Flag) {
		if !f.Hidden && f.Name != "help" && !slices.Contains(flags, f.Name) {
			flags = append(flags, f.Name)
		}
	}
	c.Flags().VisitAll(visit)
	c.PersistentFlags().VisitAll(visit)
	for _, sub := range c.Commands() {
		if !sub.Hidden {
			for _, f := range commandFlags(sub) {
				if !slices.Contains(flags, f) {
					flags = append(flags, f)
				}
			}
		}
	}
	return flags
}

var _ = Describe("Reference page", func() {
	Describe("compareFlags", func() {
		It("Should return a flag that the page does not name", func() {
			missing, extra := compareFlags(
				[]string{"listen", "data"},
				"<Field.Item name=\"--listen\" short=\"-l\">\n",
			)
			Expect(missing).To(Equal([]string{"data"}))
			Expect(extra).To(BeEmpty())
		})

		It("Should count a flag named in prose as documented", func() {
			missing, _ := compareFlags(
				[]string{"version"},
				"The `version` command, or `synnax --version`, prints the version.\n",
			)
			Expect(missing).To(BeEmpty())
		})

		It("Should return each listed flag that does not exist", func() {
			missing, extra := compareFlags(
				[]string{"file"},
				"<Field.Item name=\"--old\">\n\n"+
					"- `--file` -> the binary.\n"+
					"- `--gone` -> a removed flag.\n\n"+
					"| `--table` | a |\n",
			)
			Expect(missing).To(BeEmpty())
			Expect(extra).To(Equal([]string{"old", "gone", "table"}))
		})

		It("Should not return a flag that the page names only in prose", func() {
			_, extra := compareFlags(nil, "A Driver that reads `--api-key` works.\n")
			Expect(extra).To(BeEmpty())
		})
	})

	It("Should name every flag of the synnax command and list no other", func() {
		page := string(MustSucceed(os.ReadFile(referencePage)))
		flags := append(
			commandFlags(cmd.NewCmd(start.Options{})),
			otherPlatformFlags(runtime.GOOS)...,
		)
		missing, extra := compareFlags(flags, page)
		Expect(missing).To(BeEmpty(), "flags missing from %s", referencePage)
		Expect(extra).To(BeEmpty(), "flags in %s that do not exist", referencePage)
	})
})
