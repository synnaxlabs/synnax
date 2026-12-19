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
	"bytes"
	"slices"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// OrderNames returns the four names that CreateNameOrder creates, each with prefix.
func OrderNames(prefix string) []string {
	return []string{
		prefix + "beta",
		prefix + "Alpha",
		prefix + "Gamma",
		prefix + "alpha",
	}
}

// CreateNameOrder calls create with each of OrderNames(prefix) and returns the keys in
// the order a retrieve sorts them by name. The order ignores case, and Gorp orders the
// two equal names by the trailing bytes of the key.
func CreateNameOrder[K ~[16]byte](prefix string, create func(name string) K) []K {
	names := OrderNames(prefix)
	beta := create(names[0])
	upper := create(names[1])
	gamma := create(names[2])
	lower := create(names[3])
	tie := []K{upper, lower}
	slices.SortFunc(tie, func(a, b K) int {
		slices.Reverse(a[:])
		slices.Reverse(b[:])
		return bytes.Compare(a[:], b[:])
	})
	return []K{tie[0], tie[1], beta, gamma}
}

// OrderQuery holds the parts of a retrieve request that the name order specs set. A
// zero field leaves its part of the request unset.
type OrderQuery[K any] struct {
	// Names keeps only the entries with one of these names.
	Names []string
	// SearchTerm searches the entries.
	SearchTerm string
	// Field is the field to sort by, and Descending sorts from the greatest value.
	Field      string
	Descending bool
	// After and AfterName are the key and the name of the entry to resume after.
	After     *K
	AfterName *string
	// Limit caps the number of entries that the request returns.
	Limit *uint32
}

// Named is the key and the name of an entry that a retrieve returns.
type Named[K any] struct {
	Key  K
	Name string
}

// NameOrder holds the parts of a retrieve route that the name order specs use.
type NameOrder[K ~[16]byte] struct {
	// Create creates an entry with the given name and returns its key.
	Create func(ctx ginkgo.SpecContext, name string) K
	// Grant lets the subject of Retrieve retrieve the entries.
	Grant func(ctx ginkgo.SpecContext)
	// Retrieve runs the route with the request that q describes.
	Retrieve func(ctx ginkgo.SpecContext, q OrderQuery[K]) ([]Named[K], error)
}

// DescribeNameOrder adds the specs of a retrieve route that pages by name. order runs
// in each spec, after the suite setup.
func DescribeNameOrder[K ~[16]byte](order func() NameOrder[K]) {
	ginkgo.GinkgoHelper()
	ginkgo.Describe("Order", func() {
		var prefix string
		var byName []K
		ginkgo.BeforeEach(func(ctx ginkgo.SpecContext) {
			o := order()
			prefix = uuid.New().String()
			byName = CreateNameOrder(prefix, func(name string) K {
				return o.Create(ctx, name)
			})
			o.Grant(ctx)
		})
		ginkgo.DescribeTable(
			"Should page by name, ignoring case",
			func(ctx ginkgo.SpecContext, descending bool) {
				expected := slices.Clone(byName)
				if descending {
					slices.Reverse(expected)
				}
				gomega.Expect(order().page(ctx, prefix, descending)).
					To(gomega.Equal(expected))
			},
			ginkgo.Entry("ascending", false),
			ginkgo.Entry("descending", true),
		)
		ginkgo.DescribeTable("Should reject a request",
			func(ctx ginkgo.SpecContext, q OrderQuery[K], message string) {
				gomega.Expect(order().Retrieve(ctx, q)).Error().To(gomega.SatisfyAll(
					gomega.BeAssignableToTypeOf(validate.PathError{}),
					gomega.MatchError(message),
				))
			},
			ginkgo.Entry(
				"that resumes an order without the order's value",
				OrderQuery[K]{Field: "name", After: new(K(uuid.New()))},
				"after.name: is required to resume an order by name: validation error",
			),
			ginkgo.Entry(
				"that sorts a search",
				OrderQuery[K]{SearchTerm: "beta", Field: "name"},
				"order: a search sorts by relevance: validation error",
			),
			ginkgo.Entry(
				"that sorts by an unknown field",
				OrderQuery[K]{Field: "color"},
				`order.field: "color" is not a field to sort by: validation error`,
			),
		)
	})
}

// DescribeRetrieve adds the specs of a retrieve route that filters by name, limits,
// and resumes after a key, and the specs of DescribeNameOrder. route runs in each
// spec, after the suite setup.
func DescribeRetrieve[K ~[16]byte](route func() NameOrder[K]) {
	ginkgo.GinkgoHelper()
	// create creates n entries with unique names and returns their names.
	create := func(ctx ginkgo.SpecContext, n int) []string {
		names := make([]string, n)
		for i := range names {
			names[i] = uuid.New().String()
			route().Create(ctx, names[i])
		}
		return names
	}
	retrieve := func(ctx ginkgo.SpecContext, q OrderQuery[K]) []Named[K] {
		ginkgo.GinkgoHelper()
		return testutil.MustSucceed(route().Retrieve(ctx, q))
	}
	ginkgo.It("Should leave out the entries the subject cannot retrieve", func(
		ctx ginkgo.SpecContext,
	) {
		names := create(ctx, 1)
		gomega.Expect(retrieve(ctx, OrderQuery[K]{Names: names})).To(gomega.BeEmpty())
	})
	ginkgo.It("Should cap the results at the limit", func(ctx ginkgo.SpecContext) {
		names := create(ctx, 2)
		route().Grant(ctx)
		gomega.Expect(retrieve(ctx, OrderQuery[K]{
			Names: names,
			Limit: new(uint32(1)),
		})).To(gomega.HaveLen(1))
	})
	ginkgo.It("Should page past the after key", func(ctx ginkgo.SpecContext) {
		q := OrderQuery[K]{Names: create(ctx, 2), Limit: new(uint32(1))}
		route().Grant(ctx)
		first := retrieve(ctx, q)
		gomega.Expect(first).To(gomega.HaveLen(1))
		q.After = &first[0].Key
		second := retrieve(ctx, q)
		gomega.Expect(second).To(gomega.HaveLen(1))
		gomega.Expect(second[0].Key).ToNot(gomega.Equal(first[0].Key))
	})
	ginkgo.It("Should reject a search that resumes after a key", func(
		ctx ginkgo.SpecContext,
	) {
		name := uuid.New().String()
		key := route().Create(ctx, name)
		route().Grant(ctx)
		gomega.Expect(route().Retrieve(ctx, OrderQuery[K]{
			SearchTerm: name,
			After:      &key,
		})).Error().To(gomega.MatchError(validate.ErrValidation))
	})
	ginkgo.It(
		"Should return no entries for a zero limit",
		func(ctx ginkgo.SpecContext) {
			create(ctx, 1)
			route().Grant(ctx)
			gomega.Expect(retrieve(ctx, OrderQuery[K]{Limit: new(uint32(0))})).
				To(gomega.BeEmpty())
		},
	)
	DescribeNameOrder(route)
}

// page returns the keys of the entries named with prefix, one retrieve per entry.
func (o NameOrder[K]) page(ctx ginkgo.SpecContext, prefix string, descending bool) []K {
	ginkgo.GinkgoHelper()
	q := OrderQuery[K]{
		Names:      OrderNames(prefix),
		Field:      "name",
		Descending: descending,
		Limit:      new(uint32(1)),
	}
	var keys []K
	for {
		res := testutil.MustSucceed(o.Retrieve(ctx, q))
		if len(res) == 0 {
			return keys
		}
		last := res[len(res)-1]
		keys = append(keys, last.Key)
		gomega.Expect(len(keys)).To(gomega.BeNumerically("<=", len(q.Names)))
		q.After, q.AfterName = &last.Key, &last.Name
	}
}
