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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

type fakeCloser struct {
	closed  bool
	closeFn func() error
}

func (f *fakeCloser) Close() error {
	f.closed = true
	if f.closeFn != nil {
		return f.closeFn()
	}
	return nil
}

var _ = Describe("MustOpen", func() {
	It("should return the value when the error is nil", func() {
		fc := &fakeCloser{}
		Expect(MustOpen(fc, nil)).To(BeIdenticalTo(fc))
	})

	It("should register a cleanup that closes the value", func() {
		fc := &fakeCloser{}
		DeferCleanup(func() {
			Expect(fc.closed).To(BeTrue())
		})
		MustOpen(fc, nil)
		Expect(fc.closed).To(BeFalse())
	})

	It("should fail the assertion when the error is non-nil", func() {
		failures := InterceptGomegaFailures(func() {
			MustOpen(&fakeCloser{}, errors.New("boom"))
		})
		Expect(failures).ToNot(BeEmpty())
	})
})

type fakeContextCloser struct{ closed bool }

var _ interface {
	Close(ctx context.Context) error
} = (*fakeContextCloser)(nil)

func (f *fakeContextCloser) Close(ctx context.Context) error {
	f.closed = ctx.Done() != nil
	return nil
}

var _ = Describe("MustOpenContext", func() {
	It("should return the value when the error is nil", func() {
		fc := &fakeContextCloser{}
		Expect(MustOpenContext(fc, nil)).To(BeIdenticalTo(fc))
	})

	It("should register a cleanup that closes the value under a ctx", func() {
		fc := &fakeContextCloser{}
		DeferCleanup(func() { Expect(fc.closed).To(BeTrue()) })
		MustOpenContext(fc, nil)
		Expect(fc.closed).To(BeFalse())
	})

	It("should fail the assertion when the error is non-nil", func() {
		failures := InterceptGomegaFailures(func() {
			MustOpenContext(&fakeContextCloser{}, errors.New("boom"))
		})
		Expect(failures).ToNot(BeEmpty())
	})
})

var _ = Describe("DeferCloseContext", func() {
	It("should register a cleanup that closes the value under a ctx", func() {
		fc := &fakeContextCloser{}
		DeferCleanup(func() { Expect(fc.closed).To(BeTrue()) })
		Expect(DeferCloseContext(fc)).To(BeIdenticalTo(fc))
		Expect(fc.closed).To(BeFalse())
	})
})

type fakeCommitter struct {
	end        int
	authorized bool
	err        error
}

func (c fakeCommitter) Commit() (int, bool, error) {
	return c.end, c.authorized, c.err
}

var _ = Describe("MustCommit", func() {
	It("should return the end of an authorized commit", func() {
		Expect(MustCommit(fakeCommitter{end: 42, authorized: true})).To(Equal(42))
	})

	It("should fail the assertion when the commit is not authorized", func() {
		failures := InterceptGomegaFailures(func() {
			MustCommit(fakeCommitter{})
		})
		Expect(failures).ToNot(BeEmpty())
	})

	It("should fail the assertion when the error is non-nil", func() {
		failures := InterceptGomegaFailures(func() {
			MustCommit(fakeCommitter{authorized: true, err: errors.New("boom")})
		})
		Expect(failures).ToNot(BeEmpty())
	})
})

var _ = Describe("MustBeOk", func() {
	It("should return the value when ok is true", func() {
		Expect(MustBeOk(42, true)).To(Equal(42))
	})

	It("should fail the assertion when ok is false", func() {
		failures := InterceptGomegaFailures(func() { MustBeOk(42, false) })
		Expect(failures).To(ConsistOf(ContainSubstring("to be true")))
	})
})
