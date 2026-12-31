// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package launch_test

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/synnax/pkg/installation"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Await", func() {
	var (
		dir      string
		reporter *installation.Reporter
	)
	BeforeEach(func() {
		dir = filepath.Join(GinkgoT().TempDir(), "state")
		reporter = MustSucceed(installation.OpenReporter(installation.ReporterConfig{
			Dir:      dir,
			Version:  "0.64.0",
			Interval: time.Millisecond,
		}))
		DeferCleanup(func() { reporter.Close(nil) })
	})
	shows := func(state installation.State) bool { return state.ConsoleUpdates }
	never := func(installation.State) bool { return false }
	phase := func() (installation.Phase, error) {
		state, err := installation.ReadState(dir)
		if err != nil || state == nil {
			return "", err
		}
		return state.Phase, nil
	}
	// expectNoWait checks that Await does not wait for a state that never comes.
	expectNoWait := func(ctx SpecContext) {
		GinkgoHelper()
		began := time.Now()
		launch.Await(ctx, dir, never)
		Expect(time.Since(began)).To(BeNumerically("<", 4*time.Second))
	}

	It("Should return once the Core shows the state", func(ctx SpecContext) {
		reporter.Running(nil)
		Eventually(phase).Should(Equal(installation.PhaseRunning))
		time.AfterFunc(200*time.Millisecond, func() { reporter.ConsoleUpdates(true) })
		launch.Await(ctx, dir, shows)
		Expect(installation.ReadState(dir)).
			To(HaveValue(HaveField("ConsoleUpdates", BeTrue())))
	})

	It("Should not wait for a Core that starts, and for one that stopped", func(
		ctx SpecContext,
	) {
		expectNoWait(ctx)
		reporter.Close(nil)
		expectNoWait(ctx)
	})

	It("Should not wait for a Core that ended with no report", func(ctx SpecContext) {
		reporter.Running(nil)
		Eventually(phase).Should(Equal(installation.PhaseRunning))
		state := MustSucceed(installation.ReadState(dir))
		state.Started--
		Expect(os.WriteFile(
			filepath.Join(dir, "core.json"),
			MustSucceed(json.Marshal(state)),
			0o600,
		)).To(Succeed())
		expectNoWait(ctx)
	})

	It("Should not wait when no Core reports", func(ctx SpecContext) {
		dir = filepath.Join(GinkgoT().TempDir(), "none")
		expectNoWait(ctx)
	})
})
