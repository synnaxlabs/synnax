// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package manager_test

import (
	"bufio"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/manager/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	// envCalls names the file that gets a line for each call of the tool.
	envCalls = "SYNNAX_TEST_MANAGER_CALLS"
	// envFail makes each call of the tool fail.
	envFail = "SYNNAX_TEST_MANAGER_FAIL"
	// envVanish makes each call of the tool take the tool out of its folder, as an
	// antivirus program can.
	envVanish = "SYNNAX_TEST_MANAGER_VANISH"
)

// TestMain acts as the tool when a spec, or the package, starts a copy of the test
// binary with a verb of the tool.
func TestMain(m *testing.M) {
	if len(os.Args) < 2 {
		os.Exit(m.Run())
	}
	switch os.Args[1] {
	case "register", "unregister":
		if err := errors.Combine(vanish(), recordCall()); err != nil {
			log.SetFlags(0)
			log.Fatal(err)
		}
	case "open":
		// The tool stays open until the spec closes its input.
		if _, err := bufio.NewReader(os.Stdin).ReadByte(); err != nil {
			os.Exit(0)
		}
	default:
		os.Exit(m.Run())
	}
}

// vanish moves the tool one folder up, because Windows cannot delete an open program.
func vanish() error {
	if os.Getenv(envVanish) == "" {
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	_, program, _ := testutil.Paths()
	folder := strings.TrimSuffix(filepath.ToSlash(self), program)
	part, _, _ := strings.Cut(program, "/")
	return os.Rename(
		filepath.Join(folder, part),
		filepath.Join(filepath.Dir(filepath.Clean(folder)), "vanished"),
	)
}

func recordCall() (err error) {
	if reason := os.Getenv(envFail); reason != "" {
		return errors.New(reason)
	}
	path := os.Getenv(envCalls)
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, root.Close()) }()
	f, err := root.OpenFile(
		filepath.Base(path), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600,
	)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	_, err = fmt.Fprintln(f, os.Args[1], os.Args[2])
	return err
}

func TestManager(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Manager Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()
