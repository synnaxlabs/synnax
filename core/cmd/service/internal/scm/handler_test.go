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
	"context"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/exit"
	"github.com/synnaxlabs/synnax/cmd/service/internal/scm"
	"github.com/synnaxlabs/synnax/cmd/service/internal/session"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows/svc"
)

// validConfig starts a Core that touches no other Core on the computer.
const validConfig = "listen: 127.0.0.1:0\ninsecure: true\nno-driver: true\nmem: true\n" +
	"password: synnax-test-password\n"

var _ = Describe("Handler", func() {
	type result struct {
		specific bool
		code     uint32
	}
	var (
		cfg      session.Config
		requests chan svc.ChangeRequest
		changes  chan svc.Status
		// calls is how many times the Handler called Ready.
		calls int
	)
	BeforeEach(func() {
		calls = 0
		cache := GinkgoT().TempDir()
		GinkgoT().Setenv("LocalAppData", cache)
		viper.Reset()
		DeferCleanup(viper.Reset)
		Expect(bindDefaults()).To(Succeed())
		dir := GinkgoT().TempDir()
		cfg = session.Config{
			Starting: func() error { return nil },
			Ready: func(context.Context) error {
				calls++
				return errors.New("no rights")
			},
			GoBack: func(context.Context, string) (*installation.GoBack, error) {
				return nil, nil
			},
			Resume:   func(context.Context) error { return nil },
			Path:     filepath.Join(dir, "config.yaml"),
			StateDir: filepath.Join(dir, "state"),
		}
		requests = make(chan svc.ChangeRequest)
		changes = make(chan svc.Status, 100)
	})
	execute := func(ctx context.Context, config string) <-chan result {
		GinkgoHelper()
		Expect(os.WriteFile(cfg.Path, []byte(config), 0o600)).To(Succeed())
		results := make(chan result, 1)
		go func() {
			specific, code := scm.NewHandler(ctx, cfg).Execute(nil, requests, changes)
			results <- result{specific: specific, code: code}
		}()
		return results
	}
	// states returns the states in changes, each once in a sequence.
	states := func() (states []svc.State) {
		for len(changes) > 0 {
			state := (<-changes).State
			if len(states) == 0 || states[len(states)-1] != state {
				states = append(states, state)
			}
		}
		return states
	}

	It("Should leave the report of the stop to the caller", func(ctx SpecContext) {
		results := execute(ctx, validConfig)
		Eventually(changes).Should(Receive(HaveField("State", svc.StartPending)))
		Eventually(changes).WithTimeout(time.Minute).
			Should(Receive(HaveField("State", svc.Running)))
		requests <- svc.ChangeRequest{Cmd: svc.Stop}
		Eventually(results).WithTimeout(time.Minute).Should(Receive(Equal(result{})))
		Expect(calls).To(Equal(1))
		Expect(states()).To(Equal([]svc.State{svc.StopPending}))
		Expect(MustSucceed(installation.ReadState(cfg.StateDir)).Phase).
			To(Equal(installation.PhaseStopped))
	})

	It("Should ask the Core for a restart for a control code", func(ctx SpecContext) {
		restarts := make(chan struct{}, 1)
		cfg.Restart = func() error { restarts <- struct{}{}; return nil }
		results := execute(ctx, validConfig)
		Eventually(changes).WithTimeout(time.Minute).
			Should(Receive(HaveField("State", svc.Running)))
		// Another code means nothing.
		requests <- svc.ChangeRequest{Cmd: 129}
		Consistently(restarts).ShouldNot(Receive())
		requests <- svc.ChangeRequest{Cmd: 128}
		Eventually(restarts).Should(Receive())
		requests <- svc.ChangeRequest{Cmd: svc.Stop}
		Eventually(results).WithTimeout(time.Minute).Should(Receive(Equal(result{})))
		Expect(states()).To(Equal([]svc.State{svc.Running, svc.StopPending}))
	})

	It(
		"Should return the code of an error, so that Windows starts the Core again",
		func(ctx SpecContext) {
			dir := filepath.Join(filepath.Dir(cfg.Path), "file")
			Expect(os.WriteFile(dir, nil, 0o600)).To(Succeed())
			config := "listen: 127.0.0.1:0\ninsecure: true\nno-driver: true\n" +
				"password: synnax-test-password\n" +
				"data: '" + filepath.Join(dir, "data") + "'\n"
			Eventually(execute(ctx, config)).WithTimeout(time.Minute).
				Should(Receive(Equal(result{specific: true, code: exit.Failure})))
			Expect(states()).To(Equal([]svc.State{svc.StartPending}))
			Expect(MustSucceed(installation.ReadState(cfg.StateDir)).Phase).
				To(Equal(installation.PhaseFailed))
		},
	)

	It(
		"Should return no error for a config that a person must fix",
		func(ctx SpecContext) {
			Eventually(execute(ctx, "listen: [\n")).WithTimeout(time.Minute).
				Should(Receive(Equal(result{})))
			state := MustSucceed(installation.ReadState(cfg.StateDir))
			Expect(state.Phase).To(Equal(installation.PhaseFailed))
			Expect(state.Cause.Variant).
				To(BeAssignableToTypeOf(installation.ConfigInvalidCause{}))
		},
	)
})
