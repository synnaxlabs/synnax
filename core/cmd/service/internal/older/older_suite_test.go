// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package older_test

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"testing"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

// envLock names the file that a copy of the test binary locks, as the store of a Core
// does.
const envLock = "TEST_OLDER_LOCK"

func TestMain(m *testing.M) {
	path := os.Getenv(envLock)
	if path == "" {
		os.Exit(m.Run())
	}
	if err := holdLock(path); err != nil {
		log.Fatal(err)
	}
}

// holdLock locks the file at path until the input of this process ends.
func holdLock(path string) (err error) {
	lock, err := vfs.Default.Lock(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, lock.Close()) }()
	if _, err = fmt.Println("locked"); err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, os.Stdin)
	return err
}

// startHolder starts a process that locks the file at path until the spec ends, and
// returns the ID of the process.
func startHolder(path string) uint32 {
	GinkgoHelper()
	cmd := exec.Command(MustSucceed(os.Executable()))
	cmd.Env = append(os.Environ(), envLock+"="+path)
	in := MustSucceed(cmd.StdinPipe())
	out := bufio.NewReader(MustSucceed(cmd.StdoutPipe()))
	Expect(cmd.Start()).To(Succeed())
	DeferCleanup(func() {
		Expect(in.Close()).To(Succeed())
		Expect(cmd.Wait()).To(Succeed())
	})
	Expect(out.ReadString('\n')).To(HavePrefix("locked"))
	return uint32(cmd.Process.Pid)
}

func TestOlder(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Service Older Data Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()
