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
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/older"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Find on macOS", func() {
	var (
		root string
		cfg  older.Config
		out  *strings.Builder
	)
	BeforeEach(func() {
		root = GinkgoT().TempDir()
		out = &strings.Builder{}
		cfg = older.Config{
			Home:       GinkgoT().TempDir(),
			ConfigPath: filepath.Join(root, "config.yaml"),
			Processes: func(context.Context) ([]older.Process, error) {
				return nil, nil
			},
			Timeout:       10 * time.Second,
			AccessTimeout: 10 * time.Second,
		}
	})

	// useSpotlight puts a script in the place of the Spotlight program.
	useSpotlight := func(script string) {
		GinkgoHelper()
		cfg.Places.Spotlight = filepath.Join(root, "mdfind")
		Expect(os.WriteFile(
			cfg.Places.Spotlight, []byte("#!/bin/sh\n"+script+"\n"), 0o700,
		)).To(Succeed())
	}

	It("Should count the folders that Spotlight finds", func(ctx SpecContext) {
		data := makeData(filepath.Join(root, "two words", "synnax-data"), time.Now())
		empty := filepath.Join(root, "empty", "synnax-data")
		Expect(os.MkdirAll(empty, 0o700)).To(Succeed())
		useSpotlight(`[ "$1" = -0 ] || exit 1
[ "$2" = "kMDItemFSName == 'synnax-data'" ] || exit 1
printf '%s\0%s\0' '` + data + `' '` + empty + `'`)
		Expect(MustSucceed(older.Find(ctx, out, cfg))).
			To(HaveExactElements(HaveField("Path", data)))
		Expect(out.String()).To(BeEmpty())
	})

	It("Should return the error of Spotlight", func(ctx SpecContext) {
		useSpotlight("exit 3")
		Expect(older.Find(ctx, out, cfg)).Error().To(MatchError(And(
			ContainSubstring("failed to search for folders named synnax-data"),
			ContainSubstring("exit status 3"),
		)))
	})

	It("Should stop a Spotlight search that hangs", func(ctx SpecContext) {
		data := makeData(filepath.Join(cfg.Home, "synnax-data"), time.Now())
		useSpotlight("exec /bin/sleep 60")
		cfg.Timeout = time.Second
		Expect(MustSucceed(older.Find(ctx, out, cfg))).
			To(HaveExactElements(HaveField("Path", data)))
		Expect(out.String()).To(ContainSubstring("it took longer than 1s"))
	})

	It("Should return a folder with two paths once", func(ctx SpecContext) {
		data := makeData(filepath.Join(root, "data"), time.Now())
		link := filepath.Join(cfg.Home, "synnax-data")
		Expect(os.Symlink(data, link)).To(Succeed())
		Expect(os.WriteFile(
			cfg.ConfigPath, []byte("data: "+data+"\nlisten: :9091\n"), 0o600,
		)).To(Succeed())
		Expect(MustSucceed(older.Find(ctx, out, cfg))).To(HaveExactElements(And(
			HaveField("Path", data),
			HaveField("Listen", HaveValue(Equal(":9091"))),
		)))
	})

	It("Should measure a folder behind a link", func(ctx SpecContext) {
		data := makeData(filepath.Join(root, "data"), time.Now())
		link := filepath.Join(cfg.Home, "synnax-data")
		Expect(os.Symlink(data, link)).To(Succeed())
		Expect(MustSucceed(older.Find(ctx, out, cfg))).To(HaveExactElements(And(
			HaveField("Path", link),
			HaveField("Size", HaveValue(BeEquivalentTo(10))),
		)))
	})

	DescribeTable("Should give no size of data that the person cannot read",
		func(ctx SpecContext, name string) {
			if os.Geteuid() == 0 {
				Skip("root can read each folder")
			}
			data := makeData(filepath.Join(cfg.Home, "synnax-data"), time.Now())
			lock := filepath.Join(data, "kv", "LOCK")
			Expect(os.WriteFile(lock, nil, 0o600)).To(Succeed())
			closed := filepath.Join(data, name)
			Expect(os.Chmod(closed, 0)).To(Succeed())
			DeferCleanup(os.Chmod, closed, os.FileMode(0o700))
			Expect(MustSucceed(older.Find(ctx, out, cfg))).To(HaveExactElements(And(
				HaveField("Path", data),
				HaveField("Size", BeNil()),
				HaveField("Written", Not(BeZero())),
			)))
			Expect(out.String()).To(And(
				ContainSubstring("failed to read all of "+data),
				ContainSubstring("permission denied"),
			))
			Expect(older.Look(ctx, cfg, data)).Error().To(And(
				MatchError(os.ErrPermission),
				MatchError(ContainSubstring("you cannot read all of "+data)),
			))
		},
		Entry("the lock", "kv/LOCK"),
		Entry("a store", "cesium"),
	)

	It("Should report a folder that the person cannot open", func(ctx SpecContext) {
		if os.Geteuid() == 0 {
			Skip("root can read each folder")
		}
		data := makeData(filepath.Join(cfg.Home, "synnax-data"), time.Now())
		Expect(os.Chmod(data, 0)).To(Succeed())
		DeferCleanup(os.Chmod, data, os.FileMode(0o700))
		Expect(older.Find(ctx, out, cfg)).Error().To(MatchError(os.ErrPermission))
	})
})
