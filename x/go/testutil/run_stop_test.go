// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"bytes"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

// blockUntil waits for release to close. A dump names it as the stuck function.
func blockUntil(release <-chan struct{}) error {
	<-release
	return nil
}

var _ = Describe("AwaitStop", func() {
	It("Should write the stack of every goroutine when the run does not return in "+
		"time", func() {
		release := make(chan struct{})
		DeferCleanup(func() { close(release) })
		var w bytes.Buffer
		returned := MustSucceed(AwaitStop(
			func() error { return blockUntil(release) },
			10*time.Millisecond,
			&w,
		))
		Expect(returned).To(BeFalse())
		dump := w.String()
		Expect(dump).To(HavePrefix("the run did not return within 10ms of its stop"))
		Expect(dump).To(ContainSubstring("testutil_test.blockUntil"))
		Expect(strings.Count(dump, "\ngoroutine ")).To(BeNumerically(">", 1))
	})

	It("Should return the error of a run that returns in time, and write nothing",
		func() {
			var w bytes.Buffer
			returned, err := AwaitStop(
				func() error { return errors.New("run failed") },
				time.Minute,
				&w,
			)
			Expect(returned).To(BeTrue())
			Expect(err).To(MatchError("run failed"))
			Expect(w.Len()).To(BeZero())
		},
	)
})
