// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"strings"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// Handles holds the parts of a service whose records take a handle that the handle
// specs use.
type Handles[K gorp.Key, E gorp.Entry[K]] struct {
	// DB is the database that the service stores its records in.
	DB *gorp.DB
	// New returns a record with a new key, the given name, and the given handle. The
	// records that New returns share one place.
	New func(name string, handle handle.Handle) E
	// Handle returns the handle of e.
	Handle func(e E) handle.Handle
	// Create creates e in tx through a writer of the service.
	Create func(ctx context.Context, tx gorp.Tx, e E) error
	// Stored returns the stored record with key.
	Stored func(ctx context.Context, tx gorp.Tx, key K) (E, error)
	// Matched returns the stored records whose handle matches where.
	Matched func(ctx context.Context, tx gorp.Tx, where filter.String) ([]E, error)
	// FillHandles is the method of the service.
	FillHandles func(ctx context.Context, tx gorp.Tx) error
}

// handleSpecs holds what the specs of DescribeHandles share. Each spec has its own
// record name.
type handleSpecs[K gorp.Key, E gorp.Entry[K]] struct {
	Handles[K, E]
	tx   gorp.Tx
	name string
	// made is the handle that the service makes from name.
	made handle.Handle
}

// DescribeHandles describes the handles of the records of a service. handles runs
// before each spec, after the suite setup. The specs commit nothing.
func DescribeHandles[K gorp.Key, E gorp.Entry[K]](
	handles func(ctx ginkgo.SpecContext) Handles[K, E],
) bool {
	ginkgo.GinkgoHelper()
	return ginkgo.Describe("Handles", func() {
		s := new(handleSpecs[K, E])
		ginkgo.BeforeEach(func(ctx ginkgo.SpecContext) {
			s.Handles = handles(ctx)
			s.tx = testutil.DeferClose(s.DB.OpenTx())
			s.name = "Pump " + uuid.New().String()[:8]
			s.made = handle.From(s.name, "")
		})
		s.describeCreates()
		s.describeFilter()
		s.describeFills()
	})
}

func (s *handleSpecs[K, E]) describeCreates() {
	ginkgo.It("Should make a handle from the name", func(ctx ginkgo.SpecContext) {
		first, second := s.New(s.name, ""), s.New(s.name+".", "")
		gomega.Expect(s.Create(ctx, s.tx, first)).To(gomega.Succeed())
		gomega.Expect(s.Create(ctx, s.tx, second)).To(gomega.Succeed())
		gomega.Expect(s.Handle(first)).To(gomega.Equal(s.made))
		gomega.Expect(s.Handle(second)).To(gomega.Equal(handle.Numbered(s.made, 2)))
		stored := testutil.MustSucceed(s.Stored(ctx, s.tx, second.GorpKey()))
		gomega.Expect(s.Handle(stored)).To(gomega.Equal(s.Handle(second)))
	})

	ginkgo.It("Should refuse a create with a taken handle", func(
		ctx ginkgo.SpecContext,
	) {
		gomega.Expect(s.Create(ctx, s.tx, s.New(s.name, s.made))).To(gomega.Succeed())
		gomega.Expect(s.Create(ctx, s.tx, s.New(s.name+" B", s.made))).
			To(gomega.SatisfyAll(
				gomega.MatchError(validate.ErrValidation),
				gomega.MatchError(gomega.ContainSubstring(
					"with the handle %s already exists", s.made,
				)),
			))
	})

	ginkgo.It("Should refuse a handle that no file could hold", func(
		ctx ginkgo.SpecContext,
	) {
		gomega.Expect(s.Create(ctx, s.tx, s.New(s.name, "Not A Handle"))).
			To(gomega.SatisfyAll(
				gomega.MatchError(validate.ErrValidation),
				gomega.MatchError(gomega.ContainSubstring("Handle must hold only")),
			))
	})
}

func (s *handleSpecs[K, E]) describeFilter() {
	ginkgo.DescribeTable("Should retrieve by handle", func(
		ctx ginkgo.SpecContext,
		where func(made handle.Handle) filter.String,
	) {
		target := s.New(s.name, "")
		gomega.Expect(s.Create(ctx, s.tx, target)).To(gomega.Succeed())
		gomega.Expect(s.Create(ctx, s.tx, s.New(s.name+" B", ""))).To(gomega.Succeed())
		found := testutil.MustSucceed(s.Matched(ctx, s.tx, where(s.made)))
		gomega.Expect(found).To(gomega.HaveLen(1))
		gomega.Expect(found[0].GorpKey()).To(gomega.Equal(target.GorpKey()))
	},
		ginkgo.Entry("that is equal", func(made handle.Handle) filter.String {
			return filter.String{Eq: &made}
		}),
		ginkgo.Entry("that is in a list", func(made handle.Handle) filter.String {
			return filter.String{In: []string{made, "no_such_handle"}}
		}),
		ginkgo.Entry("in other letters", func(made handle.Handle) filter.String {
			return filter.String{
				Eq: new(strings.ToUpper(made)), CaseInsensitive: true,
			}
		}),
	)
}

func (s *handleSpecs[K, E]) describeFills() {
	ginkgo.It("Should fill the handles of an older release", func(
		ctx ginkgo.SpecContext,
	) {
		// A write past the table takes no handle, as v0.62 took none.
		old := s.New(s.name, "")
		gomega.Expect(gorp.WrapWriter[K, E](s.tx).Set(ctx, old)).To(gomega.Succeed())
		gomega.Expect(s.FillHandles(ctx, s.tx)).To(gomega.Succeed())
		stored := testutil.MustSucceed(s.Stored(ctx, s.tx, old.GorpKey()))
		gomega.Expect(s.Handle(stored)).To(gomega.Equal(s.made))
	})
}
