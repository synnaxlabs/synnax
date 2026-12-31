// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package scm_test

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/scm"
	"github.com/synnaxlabs/synnax/pkg/installation"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

// These specs make a real service with its own name.
var _ = Describe("Job", func() {
	var (
		job     scm.Job
		service scm.Service
		exe     string
		folder  *os.Root
	)
	BeforeEach(func() {
		if !windows.GetCurrentProcessToken().IsElevated() {
			Skip("only an administrator can start a job")
		}
		job = scm.Job{Name: fmt.Sprintf(
			"SynnaxCoreSpecJob%d-%d",
			time.Now().UnixNano(),
			GinkgoParallelProcess(),
		)}
		service = scm.Service{Name: job.Name}
		exe = MustSucceed(os.Executable())
		folder = MustOpen(os.OpenRoot(GinkgoT().TempDir()))
		DeferCleanup(func() error { return job.Remove() })
	})
	expectGone := func(ctx SpecContext) {
		GinkgoHelper()
		Eventually(func(g Gomega) {
			g.Expect(service.Status()).Error().To(MatchError(scm.ErrNotInstalled))
		}).WithContext(ctx).Should(Succeed())
	}
	start := func() {
		GinkgoHelper()
		Expect(job.Start(
			exe,
			jobArg, job.Name, filepath.Join(folder.Name(), "session"),
		)).To(Succeed())
	}
	// finish waits for the ID of the session of the job, and lets the job end.
	finish := func(ctx SpecContext) string {
		GinkgoHelper()
		var id []byte
		Eventually(func(g Gomega) {
			var err error
			id, err = folder.ReadFile("session")
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(id).ToNot(BeEmpty())
		}).WithContext(ctx).Should(Succeed())
		Expect(service.Status()).To(HaveField("State", "Running"))
		Expect(folder.Remove("session")).To(Succeed())
		return string(id)
	}

	It("Should do the work in no session of a person, then remove itself", func(
		ctx SpecContext,
	) {
		start()
		Expect(finish(ctx)).To(Equal("0"))
		expectGone(ctx)
	}, SpecTimeout(time.Minute))

	It("Should start again just after its end", func(ctx SpecContext) {
		for range 3 {
			start()
			finish(ctx)
		}
		expectGone(ctx)
	}, SpecTimeout(2*time.Minute))

	It("Should take the place of one that a power cut ended", func(ctx SpecContext) {
		Expect(service.Install(exe, installation.StartTypeManual)).To(Succeed())
		start()
		finish(ctx)
		expectGone(ctx)
	}, SpecTimeout(time.Minute))

	It("Should leave no service when the program does not start", func(
		ctx SpecContext,
	) {
		missing := filepath.Join(GinkgoT().TempDir(), "none.exe")
		Expect(job.Start(missing)).To(MatchError(windows.ERROR_FILE_NOT_FOUND))
		expectGone(ctx)
	}, SpecTimeout(time.Minute))

	It("Should not do the work in a process that Windows did not start", func() {
		Expect(job.Run(func() error {
			defer GinkgoRecover()
			Fail("did the work")
			return nil
		})).To(MatchError(windows.ERROR_FAILED_SERVICE_CONTROLLER_CONNECT))
	})

	It("Should have nothing to remove when there is no job", func() {
		Expect(job.Remove()).To(Succeed())
	})
})
