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
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	// envCalls names the file that gets a line for each call of the tool.
	envCalls = "SYNNAX_TEST_MANAGER_CALLS"
	// envFail makes each call of the tool fail.
	envFail = "SYNNAX_TEST_MANAGER_FAIL"
)

// TestMain acts as the tool when a spec, or the package, starts a copy of the test
// binary with a verb of the tool.
func TestMain(m *testing.M) {
	if len(os.Args) < 2 {
		os.Exit(m.Run())
	}
	switch os.Args[1] {
	case "register", "unregister":
		if err := recordCall(); err != nil {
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
