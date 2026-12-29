// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package older_test

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/older"
	. "github.com/synnaxlabs/x/testutil"
)

// haveHolder matches no process, because Windows does not tell which one holds a lock.
func haveHolder(uint32) OmegaMatcher { return BeNil() }

var _ = Describe("Find on Windows", func() {
	var (
		cfg     older.Config
		out     *strings.Builder
		written = time.Date(2026, 11, 4, 10, 30, 0, 0, time.UTC)
	)
	BeforeEach(func() {
		out = &strings.Builder{}
		cfg = older.Config{
			Home:       GinkgoT().TempDir(),
			ConfigPath: "/a/path/that/no/disk/has/config.yaml",
			Processes: func(context.Context) ([]older.Process, error) {
				return nil, nil
			},
			Timeout:       10 * time.Second,
			AccessTimeout: 10 * time.Second,
		}
	})

	It("Should search the top of each disk", func(ctx SpecContext) {
		first, second := GinkgoT().TempDir(), GinkgoT().TempDir()
		cfg.Places.Disks = []string{first, second, filepath.Join(second, "absent")}
		data := makeData(filepath.Join(second, "synnax-data"), written)
		makeData(filepath.Join(first, "deeper", "synnax-data"), written)
		Expect(MustSucceed(older.Find(ctx, out, cfg))).
			To(HaveExactElements(HaveField("Path", data)))
		Expect(out.String()).To(BeEmpty())
	})

	DescribeTable("Should search the folders in the home folder",
		func(ctx SpecContext, folder string, count int) {
			makeData(filepath.Join(cfg.Home, filepath.FromSlash(folder)), written)
			Expect(MustSucceed(older.Find(ctx, out, cfg))).To(HaveLen(count))
			Expect(out.String()).To(BeEmpty())
		},
		Entry("directly in it", "synnax-data", 1),
		Entry("on the desktop", "Desktop/synnax-data", 1),
		Entry("with another case", "Desktop/Synnax-Data", 1),
		Entry("four folders deep", "OneDrive/Desktop/bench/synnax-data", 1),
		Entry("five folders deep", "OneDrive/Desktop/bench/two/synnax-data", 0),
		Entry("in the files of programs", "AppData/Local/synnax-data", 0),
	)

	It("Should return the error of a home folder that is not there", func(
		ctx SpecContext,
	) {
		cfg.Home = filepath.Join(cfg.Home, "absent")
		Expect(older.Find(ctx, out, cfg)).Error().To(MatchError(
			ContainSubstring("failed to search for folders named synnax-data"),
		))
	})

	It("Should resolve a path from the top of the current disk", func(ctx SpecContext) {
		dir := GinkgoT().TempDir()
		data := makeData(filepath.Join(dir, "data"), written)
		onDisk := strings.TrimPrefix(data, filepath.VolumeName(data))
		cfg.Processes = func(context.Context) ([]older.Process, error) {
			return []older.Process{{
				Args: []string{"synnax.exe", "start", "-d", onDisk},
				Dir:  dir + `\`,
			}}, nil
		}
		Expect(MustSucceed(older.Find(ctx, out, cfg))).
			To(HaveExactElements(HaveField("Path", data)))
	})
})
