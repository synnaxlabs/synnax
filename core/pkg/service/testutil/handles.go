// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// Handles holds the parts of a service whose records take a handle that the handle
// specs use.
type Handles[K gorp.Key, E gorp.Entry[K]] struct {
	// Tx is the transaction that Create and Set write in.
	Tx gorp.Tx
	// New returns a record with a new key, the given name, and the given handle. The
	// records that New returns share one place.
	New func(name string, handle handle.Handle) E
	// Handle returns the handle of e.
	Handle func(e E) handle.Handle
	// Create creates e through a writer of the service with the given rename if taken.
	Create func(ctx context.Context, e E, rename bool) error
	// CreateLater creates e as an upgrade does, which fills the handles after it. Nil
	// for a service that no upgrade creates records in.
	CreateLater func(ctx context.Context, e E) error
	// Set dispatches a new value of field, the handle or the name, to the record with
	// key. Nil for a service whose records keep their handles.
	Set func(ctx context.Context, key K, field string, value any) error
	// Matched returns the stored records whose handle matches where.
	Matched func(ctx context.Context, where filter.String) ([]E, error)
	// FillHandles is the method of the service. Nil for a service whose records had
	// handles from their first release.
	FillHandles func(ctx context.Context, tx gorp.Tx) error
	// Text returns the text that the handle of a record with name comes from. Nil
	// when that is the name.
	Text func(name string) string
	// Rack is the rack of the records, whose name goes after a taken handle. Zero when
	// a number does.
	Rack rack.Key
}

func (h Handles[K, E]) from(name, suffix string) handle.Handle {
	if h.Text != nil {
		name = h.Text(name)
	}
	return handle.From(name+suffix, "")
}

func (h Handles[K, E]) stored(ctx context.Context, key K) handle.Handle {
	ginkgo.GinkgoHelper()
	reader := gorp.WrapReader[K, E](h.Tx)
	e := testutil.MustSucceed(reader.Get(ctx, key))
	return h.Handle(e)
}

// handleSpecs holds what the specs of DescribeHandles share. Each spec has its own
// record name.
type handleSpecs[K gorp.Key, E gorp.Entry[K]] struct {
	Handles[K, E]
	name string
	// made is the handle that the service makes from name.
	made handle.Handle
}

// clashed returns the handle that the service makes from the name when another record
// has made.
func (s *handleSpecs[K, E]) clashed(ctx context.Context) handle.Handle {
	ginkgo.GinkgoHelper()
	if s.Rack == 0 {
		return handle.Numbered(s.made, 2)
	}
	racks := gorp.WrapReader[rack.Key, *rack.Rack](s.Tx)
	r := testutil.MustSucceed(racks.Get(ctx, s.Rack))
	return s.from(s.name, " "+r.Name)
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
			s.name = "Pump " + uuid.New().String()[:8]
			s.made = s.from(s.name, "")
		})
		s.describeCreates()
		s.describeFilter()
		s.describeFills()
		s.describeChanges()
	})
}

func refuse(message string) gomega.OmegaMatcher {
	return gomega.SatisfyAll(
		gomega.MatchError(validate.ErrValidation),
		gomega.MatchError(gomega.ContainSubstring(message)),
	)
}

func (s *handleSpecs[K, E]) describeCreates() {
	ginkgo.It("Should make a handle from the name", func(ctx ginkgo.SpecContext) {
		first, second := s.New(s.name, ""), s.New(s.name+".", "")
		gomega.Expect(s.Create(ctx, first, false)).To(gomega.Succeed())
		gomega.Expect(s.Create(ctx, second, false)).To(gomega.Succeed())
		clashed := s.clashed(ctx)
		gomega.Expect(s.Handle(first)).To(gomega.Equal(s.made))
		gomega.Expect(s.Handle(second)).To(gomega.Equal(clashed))
		gomega.Expect(s.stored(ctx, second.GorpKey())).To(gomega.Equal(clashed))
	})

	ginkgo.It("Should refuse a create with a taken handle", func(
		ctx ginkgo.SpecContext,
	) {
		gomega.Expect(s.Create(ctx, s.New(s.name, s.made), false)).To(gomega.Succeed())
		gomega.Expect(s.Create(ctx, s.New(s.name+" B", s.made), false)).
			To(refuse("with the handle " + s.made + " already exists"))
	})

	ginkgo.It("Should number a taken handle with rename if taken", func(
		ctx ginkgo.SpecContext,
	) {
		gomega.Expect(s.Create(ctx, s.New(s.name, s.made), false)).
			To(gomega.Succeed())
		restored := s.New(s.name+" B", s.made)
		gomega.Expect(s.Create(ctx, restored, true)).To(gomega.Succeed())
		gomega.Expect(s.stored(ctx, restored.GorpKey())).
			To(gomega.Equal(handle.Numbered(s.made, 2)))
	})

	ginkgo.It("Should refuse a handle that no file could hold", func(
		ctx ginkgo.SpecContext,
	) {
		gomega.Expect(s.Create(ctx, s.New(s.name, "Not A Handle"), false)).
			To(refuse("Handle must hold only"))
	})
}

func (s *handleSpecs[K, E]) describeFilter() {
	ginkgo.DescribeTable("Should retrieve by handle", func(
		ctx ginkgo.SpecContext,
		where func(made handle.Handle) filter.String,
	) {
		target := s.New(s.name, "")
		gomega.Expect(s.Create(ctx, target, false)).To(gomega.Succeed())
		gomega.Expect(s.Create(ctx, s.New(s.name+" B", ""), false)).To(gomega.Succeed())
		found := testutil.MustSucceed(s.Matched(ctx, where(s.made)))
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
		if s.FillHandles == nil {
			ginkgo.Skip("no release stored a record of the service without a handle")
		}
		// A write past the table takes no handle, as v0.62 took none.
		old := s.New(s.name, "")
		gomega.Expect(gorp.WrapWriter[K, E](s.Tx).Set(ctx, old)).
			To(gomega.Succeed())
		gomega.Expect(s.FillHandles(ctx, s.Tx)).To(gomega.Succeed())
		gomega.Expect(s.stored(ctx, old.GorpKey())).To(gomega.Equal(s.made))
	})

	ginkgo.It("Should leave a handle to the fill of an upgrade", func(
		ctx ginkgo.SpecContext,
	) {
		if s.CreateLater == nil {
			ginkgo.Skip("no upgrade creates records in the service")
		}
		e := s.New(s.name, "")
		gomega.Expect(s.CreateLater(ctx, e)).To(gomega.Succeed())
		gomega.Expect(s.stored(ctx, e.GorpKey())).To(gomega.BeEmpty())
		gomega.Expect(s.FillHandles(ctx, s.Tx)).To(gomega.Succeed())
		gomega.Expect(s.stored(ctx, e.GorpKey())).To(gomega.Equal(s.made))
	})
}

func (s *handleSpecs[K, E]) describeChanges() {
	ginkgo.Describe("Changes", func() {
		var first, second E
		ginkgo.BeforeEach(func(ctx ginkgo.SpecContext) {
			if s.Set == nil {
				ginkgo.Skip("the records of the service keep their handles")
			}
			first, second = s.New(s.name, ""), s.New(s.name+" B", "")
			gomega.Expect(s.Create(ctx, first, false)).To(gomega.Succeed())
			gomega.Expect(s.Create(ctx, second, false)).To(gomega.Succeed())
		})

		ginkgo.It("Should take a free handle", func(ctx ginkgo.SpecContext) {
			gomega.Expect(s.Set(ctx, first.GorpKey(), "handle", "renamed")).
				To(gomega.Succeed())
			gomega.Expect(s.stored(ctx, first.GorpKey())).
				To(gomega.BeEquivalentTo("renamed"))
		})

		ginkgo.It("Should refuse a taken handle", func(ctx ginkgo.SpecContext) {
			gomega.Expect(s.Set(ctx, second.GorpKey(), "handle", s.made)).
				To(refuse("with the handle " + s.made + " already exists"))
		})

		ginkgo.It("Should refuse to clear a handle", func(ctx ginkgo.SpecContext) {
			gomega.Expect(s.Set(ctx, first.GorpKey(), "handle", "")).
				To(refuse("handle"))
			gomega.Expect(s.stored(ctx, first.GorpKey())).To(gomega.Equal(s.made))
		})

		ginkgo.It("Should move a handle that comes from the name with a new name", func(
			ctx ginkgo.SpecContext,
		) {
			name := "New " + s.name
			gomega.Expect(s.Set(ctx, first.GorpKey(), "name", name)).
				To(gomega.Succeed())
			gomega.Expect(s.stored(ctx, first.GorpKey())).
				To(gomega.Equal(s.from(name, "")))
		})

		ginkgo.It("Should move a handle that a create changed on a clash", func(
			ctx ginkgo.SpecContext,
		) {
			clashed := s.New(s.name+".", "")
			gomega.Expect(s.Create(ctx, clashed, false)).To(gomega.Succeed())
			gomega.Expect(s.stored(ctx, clashed.GorpKey())).
				ToNot(gomega.Equal(s.made))
			name := "New " + s.name
			gomega.Expect(s.Set(ctx, clashed.GorpKey(), "name", name)).
				To(gomega.Succeed())
			gomega.Expect(s.stored(ctx, clashed.GorpKey())).
				To(gomega.Equal(s.from(name, "")))
		})

		ginkgo.It(
			"Should give the handle of a create when that of a new name is taken",
			func(
				ctx ginkgo.SpecContext,
			) {
				gomega.Expect(s.Set(ctx, second.GorpKey(), "name", s.name+".")).
					To(gomega.Succeed())
				gomega.Expect(s.stored(ctx, second.GorpKey())).
					To(gomega.Equal(s.clashed(ctx)))
			},
		)

		ginkgo.It("Should keep a handle that a person set when the name changes", func(
			ctx ginkgo.SpecContext,
		) {
			key := first.GorpKey()
			gomega.Expect(s.Set(ctx, key, "handle", "by_hand")).To(gomega.Succeed())
			gomega.Expect(s.Set(ctx, key, "name", "New "+s.name)).
				To(gomega.Succeed())
			gomega.Expect(s.stored(ctx, key)).To(gomega.BeEquivalentTo("by_hand"))
		})
	})
}
