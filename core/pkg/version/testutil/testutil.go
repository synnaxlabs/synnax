// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil writes fake Core binaries for specs.
package testutil

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/x/testutil"
)

// trailer is before the version at the end of a fake Core binary for Windows.
const trailer = "\nfake Core "

// WriteBinary writes a fake Core binary to path, which only prints the given version.
// Windows runs no script, so the binary there is a copy of the test binary, whose
// TestMain must call RunBinary first.
func WriteBinary(path, version string) {
	ginkgo.GinkgoHelper()
	binary := fmt.Appendf(
		nil,
		"#!/bin/sh\necho 'Synnax %s (commit: abc1234)'\n",
		version,
	)
	if runtime.GOOS == "windows" {
		self := testutil.MustSucceed(os.Executable())
		binary = append(
			testutil.MustSucceed(os.ReadFile(filepath.Clean(self))),
			trailer+version...,
		)
	}
	dir := testutil.MustSucceed(os.OpenRoot(filepath.Dir(path)))
	gomega.Expect(dir.WriteFile(filepath.Base(path), binary, 0o755)).
		To(gomega.Succeed())
	gomega.Expect(dir.Close()).To(gomega.Succeed())
}

// RunBinary prints the version and exits when this process runs a binary of
// WriteBinary. It does nothing in the test binary itself.
func RunBinary() {
	if runtime.GOOS != "windows" {
		return
	}
	version, ok := own()
	if !ok {
		return
	}
	if _, err := fmt.Fprintf(
		os.Stdout,
		"Synnax %s (commit: abc1234)\n",
		version,
	); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

// own returns the version at the end of the binary of this process.
func own() (string, bool) {
	self, err := os.Executable()
	if err != nil {
		return "", false
	}
	f, err := os.Open(filepath.Clean(self))
	if err != nil {
		return "", false
	}
	const size = 64
	end := make([]byte, size)
	info, err := f.Stat()
	if err == nil {
		_, err = f.ReadAt(end, info.Size()-size)
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return "", false
	}
	_, version, ok := strings.Cut(string(end), trailer)
	return version, ok
}
