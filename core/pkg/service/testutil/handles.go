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
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// Handles holds the parts of a service whose records take a handle that the handle
// specs use.
type Handles[K gorp.Key, E gorp.Entry[K]] struct {
	// Tx is the transaction that Create and SetHandle write in.
	Tx gorp.Tx
	// New returns a record with a new key, the given name, and the given handle. The
	// records that New returns share one place.
	New func(name string, handle handle.Handle) E
	// Handle returns the handle of e.
	Handle func(e E) handle.Handle
	// Create creates e through a writer of the service.
	Create func(ctx context.Context, e E) error
	// CreateLater creates e as an upgrade does, which fills the handles after it. Nil
	// for a service that no upgrade creates records in.
	CreateLater func(ctx context.Context, e E) error
	// SetHandle dispatches a new handle to the record with key. Nil for a service
	// whose records keep their handles.
	SetHandle func(ctx context.Context, key K, h handle.Handle) error
	// Matched returns the stored records whose handle matches where.
	Matched func(ctx context.Context, where filter.String) ([]E, error)
	// FillHandles is the method of the service.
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

// DescribeHandles describes the handles of the records of a service. handles runs
// before each spec, after the suite setup. The specs commit nothing.
func DescribeHandles[K gorp.Key, E gorp.Entry[K]](
	handles func(ctx ginkgo.SpecContext) Handles[K, E],
) bool {
	ginkgo.GinkgoHelper()
	return ginkgo.Describe("Handles", func() {
		var (
			h    Handles[K, E]
			name string
			made handle.Handle
		)
		ginkgo.BeforeEach(func(ctx ginkgo.SpecContext) {
			h = handles(ctx)
			name = "Pump " + uuid.New().String()[:8]
			made = h.from(name, "")
		})
		refuse := func(message string) gomega.OmegaMatcher {
			return gomega.SatisfyAll(
				gomega.MatchError(validate.ErrValidation),
				gomega.MatchError(gomega.ContainSubstring(message)),
			)
		}

		ginkgo.It("Should make a handle from the name", func(ctx ginkgo.SpecContext) {
			first, second := h.New(name, ""), h.New(name+".", "")
			gomega.Expect(h.Create(ctx, first)).To(gomega.Succeed())
			gomega.Expect(h.Create(ctx, second)).To(gomega.Succeed())
			clashed := handle.Numbered(made, 2)
			if h.Rack != 0 {
				racks := gorp.WrapReader[rack.Key, *rack.Rack](h.Tx)
				r := testutil.MustSucceed(racks.Get(ctx, h.Rack))
				clashed = h.from(name, " "+r.Name)
			}
			gomega.Expect(h.Handle(first)).To(gomega.Equal(made))
			gomega.Expect(h.Handle(second)).To(gomega.Equal(clashed))
			gomega.Expect(h.stored(ctx, second.GorpKey())).To(gomega.Equal(clashed))
		})

		ginkgo.It("Should refuse a create with a taken handle", func(
			ctx ginkgo.SpecContext,
		) {
			gomega.Expect(h.Create(ctx, h.New(name, made))).To(gomega.Succeed())
			gomega.Expect(h.Create(ctx, h.New(name+" B", made))).
				To(refuse("with the handle " + string(made) + " already exists"))
		})

		ginkgo.It("Should refuse a handle that no file could hold", func(
			ctx ginkgo.SpecContext,
		) {
			gomega.Expect(h.Create(ctx, h.New(name, "Not A Handle"))).
				To(refuse("Handle must hold only"))
		})

		ginkgo.DescribeTable("Should retrieve by handle", func(
			ctx ginkgo.SpecContext,
			where func(made handle.Handle) filter.String,
		) {
			target := h.New(name, "")
			gomega.Expect(h.Create(ctx, target)).To(gomega.Succeed())
			gomega.Expect(h.Create(ctx, h.New(name+" B", ""))).To(gomega.Succeed())
			found := testutil.MustSucceed(h.Matched(ctx, where(made)))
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

		ginkgo.It("Should fill the handles of an older release", func(
			ctx ginkgo.SpecContext,
		) {
			// A write past the table takes no handle, as v0.62 took none.
			old := h.New(name, "")
			gomega.Expect(gorp.WrapWriter[K, E](h.Tx).Set(ctx, old)).
				To(gomega.Succeed())
			gomega.Expect(h.FillHandles(ctx, h.Tx)).To(gomega.Succeed())
			gomega.Expect(h.stored(ctx, old.GorpKey())).To(gomega.Equal(made))
		})

		ginkgo.It("Should leave a handle to the fill of an upgrade", func(
			ctx ginkgo.SpecContext,
		) {
			if h.CreateLater == nil {
				ginkgo.Skip("no upgrade creates records in the service")
			}
			e := h.New(name, "")
			gomega.Expect(h.CreateLater(ctx, e)).To(gomega.Succeed())
			gomega.Expect(h.stored(ctx, e.GorpKey())).To(gomega.BeEmpty())
			gomega.Expect(h.FillHandles(ctx, h.Tx)).To(gomega.Succeed())
			gomega.Expect(h.stored(ctx, e.GorpKey())).To(gomega.Equal(made))
		})

		ginkgo.Describe("Changes", func() {
			var first, second E
			ginkgo.BeforeEach(func(ctx ginkgo.SpecContext) {
				if h.SetHandle == nil {
					ginkgo.Skip("the records of the service keep their handles")
				}
				first, second = h.New(name, ""), h.New(name+" B", "")
				gomega.Expect(h.Create(ctx, first)).To(gomega.Succeed())
				gomega.Expect(h.Create(ctx, second)).To(gomega.Succeed())
			})

			ginkgo.It("Should take a free handle", func(ctx ginkgo.SpecContext) {
				gomega.Expect(h.SetHandle(ctx, first.GorpKey(), "renamed")).
					To(gomega.Succeed())
				gomega.Expect(h.stored(ctx, first.GorpKey())).
					To(gomega.BeEquivalentTo("renamed"))
			})

			ginkgo.It("Should refuse a taken handle", func(ctx ginkgo.SpecContext) {
				gomega.Expect(h.SetHandle(ctx, second.GorpKey(), made)).
					To(refuse("with the handle " + string(made) + " already exists"))
			})

			ginkgo.It("Should refuse to clear a handle", func(ctx ginkgo.SpecContext) {
				gomega.Expect(h.SetHandle(ctx, first.GorpKey(), "")).
					To(refuse("handle"))
				gomega.Expect(h.stored(ctx, first.GorpKey())).To(gomega.Equal(made))
			})
		})
	})
}
