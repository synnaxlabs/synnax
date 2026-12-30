// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !windows

package session_test

import (
	"context"
	"crypto/fips140"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/session"
	"github.com/synnaxlabs/synnax/pkg/installation"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("FIPS mode", func() {
	It("Should not run a Core that cannot enter FIPS mode, and log why", func(
		ctx SpecContext,
	) {
		if fips140.Enabled() {
			Skip("these specs run in FIPS mode")
		}
		isolate()
		DeferCleanup(debug.SetCrashOutput, (*os.File)(nil), debug.CrashOptions{})
		dir := GinkgoT().TempDir()
		config, log := filepath.Join(dir, "config.yaml"), filepath.Join(dir, "core.log")
		content := valid + "fips: true\nlog-file-path: '" + log + "'\n"
		Expect(os.WriteFile(config, []byte(content), 0o600)).To(Succeed())
		// The Core takes this for its second start.
		GinkgoT().Setenv("GODEBUG", "fips140=on")
		const reason = "the FIPS mode of Go stays off"
		Expect(session.Run(ctx, session.Config{
			Path:        config,
			StateDir:    filepath.Join(dir, "state"),
			StopTimeout: time.Minute,
			Starting:    func() error { return nil },
			Ready: func(context.Context) error {
				Fail("the Core started")
				return nil
			},
			GoBack: func(context.Context, string) (*installation.GoBack, error) {
				return nil, nil
			},
			Resume: func(context.Context) error { return nil },
		})).To(MatchError(ContainSubstring(reason)))
		Expect(
			string(MustSucceed(os.ReadFile(filepath.Clean(log)))),
		).To(ContainSubstring(reason))
	})
})
