// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"context"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

func TestWriter(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	SetDefaultEventuallyTimeout(30 * time.Second)
	EnforceDefaultTimeoutsWhenUsingContexts()
	RunSpecs(t, "Distribution Framer Writer Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// crashImage returns a copy of fsys as a crash leaves it now. It holds each write and
// removal that starts during the copy: Cesium writes its log in the background, and a
// crash leaves no frame of the log without the one before it, but a copy between two
// writes can.
func crashImage(fsys *FaultyFS) fs.FS {
	GinkgoHelper()
	image, release := fs.NewMem(), make(chan struct{})
	hold := func() { <-release }
	fsys.SetOptions(
		WithBeforeWrite(func(string) { hold() }),
		WithBeforeRemove(hold),
	)
	defer func() {
		fsys.SetOptions()
		close(release)
	}()
	Expect(fs.CopyDir(fsys, image, "")).To(Succeed())
	return image
}

var testSubject = control.Subject{Name: "test_writer"}

// receive waits until ch has a value and returns it, so that the caller can assert on
// the value and see it in the failure.
func receive[T any](ctx context.Context, ch <-chan T) T {
	GinkgoHelper()
	var v T
	Eventually(ctx, ch).Should(Receive(&v))
	return v
}

// callLimit bounds each call that could wait for a lock forever.
const callLimit = 10 * time.Second

// within returns what f returns, and fails when f does not return in time.
func within(call string, f func() error) error {
	GinkgoHelper()
	var (
		done = make(chan error, 1)
		err  error
	)
	go func() {
		defer GinkgoRecover()
		done <- f()
	}()
	Eventually(done, callLimit).Should(Receive(&err), "%s did not return", call)
	return err
}

// allowed returns the error of a call of a session, or an error when the session was
// not authorized.
func allowed(call string, authorized bool, err error) error {
	if err == nil && !authorized {
		return errors.Newf("%s was not authorized", call)
	}
	return err
}
