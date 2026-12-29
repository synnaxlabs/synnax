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
	"password: test-password\n"

var _ = Describe("Handler", func() {
	type result struct {
		specific bool
		code     uint32
	}
	var (
		handler  scm.Handler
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
		handler = scm.Handler{Session: session.Config{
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
		}}
		requests = make(chan svc.ChangeRequest)
		changes = make(chan svc.Status, 100)
	})
	execute := func(config string) <-chan result {
		GinkgoHelper()
		Expect(os.WriteFile(handler.Session.Path, []byte(config), 0o600)).To(Succeed())
		results := make(chan result, 1)
		go func() {
			specific, code := handler.Execute(nil, requests, changes)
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

	It("Should leave the report of the stop to the caller", func() {
		results := execute(validConfig)
		Eventually(changes).Should(Receive(HaveField("State", svc.StartPending)))
		Eventually(changes).WithTimeout(time.Minute).
			Should(Receive(HaveField("State", svc.Running)))
		requests <- svc.ChangeRequest{Cmd: svc.Stop}
		Eventually(results).WithTimeout(time.Minute).Should(Receive(Equal(result{})))
		Expect(calls).To(Equal(1))
		Expect(states()).To(Equal([]svc.State{svc.StopPending}))
		Expect(MustSucceed(installation.ReadState(handler.Session.StateDir)).Phase).
			To(Equal(installation.PhaseStopped))
	})

	It("Should ask the Core for a restart or a move for a control code", func() {
		restarts, moves := make(chan struct{}, 1), make(chan struct{}, 1)
		handler.Session.Restart = func() error { restarts <- struct{}{}; return nil }
		handler.Session.Move = func() error { moves <- struct{}{}; return nil }
		results := execute(validConfig)
		Eventually(changes).WithTimeout(time.Minute).
			Should(Receive(HaveField("State", svc.Running)))
		// Another code means nothing.
		requests <- svc.ChangeRequest{Cmd: 130}
		requests <- svc.ChangeRequest{Cmd: 129}
		Eventually(moves).Should(Receive())
		Expect(restarts).ToNot(Receive())
		requests <- svc.ChangeRequest{Cmd: 128}
		Eventually(restarts).Should(Receive())
		Expect(moves).ToNot(Receive())
		requests <- svc.ChangeRequest{Cmd: svc.Stop}
		Eventually(results).WithTimeout(time.Minute).Should(Receive(Equal(result{})))
		Expect(states()).To(Equal([]svc.State{svc.Running, svc.StopPending}))
	})

	It(
		"Should return the code of an error, so that Windows starts the Core again",
		func() {
			dir := filepath.Join(filepath.Dir(handler.Session.Path), "file")
			Expect(os.WriteFile(dir, nil, 0o600)).To(Succeed())
			config := "listen: 127.0.0.1:0\ninsecure: true\nno-driver: true\n" +
				"password: test-password\ndata: '" + filepath.Join(dir, "data") + "'\n"
			Eventually(execute(config)).WithTimeout(time.Minute).
				Should(Receive(Equal(result{specific: true, code: exit.Failure})))
			Expect(states()).To(Equal([]svc.State{svc.StartPending}))
			Expect(MustSucceed(installation.ReadState(handler.Session.StateDir)).Phase).
				To(Equal(installation.PhaseFailed))
		},
	)

	It("Should return no error for a config that a person must fix", func() {
		Eventually(execute("listen: [\n")).WithTimeout(time.Minute).
			Should(Receive(Equal(result{})))
		state := MustSucceed(installation.ReadState(handler.Session.StateDir))
		Expect(state.Phase).To(Equal(installation.PhaseFailed))
		Expect(state.Cause.Variant).
			To(BeAssignableToTypeOf(installation.ConfigInvalidCause{}))
	})
})
