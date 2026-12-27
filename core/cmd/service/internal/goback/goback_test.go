// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package goback_test

import (
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/goback"
	"github.com/synnaxlabs/synnax/pkg/installation"
	storagetest "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	versiontest "github.com/synnaxlabs/synnax/pkg/version/testutil"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Find", func() {
	var (
		inst installation.Installation
		old  string
		back installation.GoBack
	)
	// After an update from 0.62.1 to 0.63.0.
	BeforeEach(func() {
		dir := GinkgoT().TempDir()
		inst = installation.Installation{
			Binary: filepath.Join(dir, "synnax.exe"),
			Data:   filepath.Join(dir, "data"),
		}
		old = inst.Old()
		versiontest.WriteBinary(inst.Binary, "0.63.0")
		versiontest.WriteBinary(old, "0.62.1")
		storagetest.WriteBackup(inst.Data, "0000000001-0.61.0")
		storagetest.WriteBackup(inst.Data, "0000000002-0.62.1", "cesium/1/meta.json")
		back = installation.GoBack{
			Version: "0.62.1",
			Created: telem.NewTimeStamp(time.Unix(2, 0)),
		}
	})
	put := func(name, content string) {
		GinkgoHelper()
		path := filepath.Join(inst.Data, name)
		Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(Succeed())
		Expect(os.WriteFile(path, []byte(content), 0o600)).To(Succeed())
	}
	find := func(ctx SpecContext) (*installation.GoBack, error) {
		return goback.Find(ctx, inst, func(v string) bool { return v == "0.61.0" })
	}

	It("Should find the version before the last update", func(ctx SpecContext) {
		put("VERSION", "0.63.0")
		Expect(find(ctx)).To(HaveValue(Equal(back)))
	})

	It("Should tell when the undo loses telemetry", func(ctx SpecContext) {
		put("VERSION", "0.63.0")
		put("cesium/0000000000000001.head", "")
		back.LosesTelemetry = true
		Expect(find(ctx)).To(HaveValue(Equal(back)))
	})

	It("Should find the old binary after the Core undid the update", func(
		ctx SpecContext,
	) {
		put("VERSION", "0.62.1")
		put("cesium/0000000000000001.head", "")
		Expect(find(ctx)).To(HaveValue(Equal(back)))
	})

	It("Should finish an undo that stopped, and tell that it removes the tool", func(
		ctx SpecContext,
	) {
		put("VERSION", "0.61.0")
		put("RESTORING", "0000000001-0.61.0")
		versiontest.WriteBinary(old, "0.61.0")
		Expect(find(ctx)).To(HaveValue(Equal(installation.GoBack{
			Version:     "0.61.0",
			Created:     telem.NewTimeStamp(time.Unix(1, 0)),
			RemovesTool: true,
		})))
	})

	It("Should go back with a backup of data that no Core put a version in", func(
		ctx SpecContext,
	) {
		put("VERSION", "0.63.0")
		storagetest.WriteBackup(inst.Data, "0000000003-unknown")
		versiontest.WriteBinary(old, "0.61.0")
		Expect(find(ctx)).To(HaveValue(Equal(installation.GoBack{
			Version:     "0.61.0",
			Created:     telem.NewTimeStamp(time.Unix(3, 0)),
			RemovesTool: true,
		})))
	})

	Describe("With nothing to go back to", func() {
		BeforeEach(func() { put("VERSION", "0.63.0") })

		It("Should find nothing with no old binary", func(ctx SpecContext) {
			Expect(os.Remove(old)).To(Succeed())
			Expect(os.RemoveAll(inst.Data)).To(Succeed())
			Expect(find(ctx)).To(BeNil())
		})

		It("Should find nothing with no backup", func(ctx SpecContext) {
			Expect(os.RemoveAll(filepath.Join(inst.Data, "backups"))).To(Succeed())
			Expect(find(ctx)).To(BeNil())
		})

		It("Should find nothing with a binary of another version", func(
			ctx SpecContext,
		) {
			versiontest.WriteBinary(old, "0.61.0")
			Expect(find(ctx)).To(BeNil())
		})

		It("Should find nothing when the backup of an undo is gone", func(
			ctx SpecContext,
		) {
			put("RESTORING", "0000000009-0.50.0")
			Expect(find(ctx)).To(BeNil())
		})
	})

	It("Should return an error when the old binary does not run", func(
		ctx SpecContext,
	) {
		put("VERSION", "0.63.0")
		Expect(os.WriteFile(old, []byte("broken"), 0o755)).To(Succeed())
		Expect(find(ctx)).Error().To(MatchError(HavePrefix("failed to run ")))
	})
})
