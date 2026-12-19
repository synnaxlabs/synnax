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
	"cmp"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("CreateNameOrder", func() {
	It("Should create each order name with the prefix", func() {
		var created []string
		CreateNameOrder("p-", func(name string) uuid.UUID {
			created = append(created, name)
			return uuid.New()
		})
		Expect(created).To(Equal(OrderNames("p-")))
		Expect(created).To(Equal([]string{"p-beta", "p-Alpha", "p-Gamma", "p-alpha"}))
	})

	It("Should order the equal names by the trailing bytes of the key", func() {
		keys := map[string]uuid.UUID{
			"beta":  {0: 1},
			"Alpha": {0: 9, 15: 2},
			"Gamma": {0: 3},
			"alpha": {0: 1, 15: 1},
		}
		Expect(CreateNameOrder("", func(name string) uuid.UUID {
			return keys[name]
		})).To(Equal([]uuid.UUID{
			keys["alpha"],
			keys["Alpha"],
			keys["beta"],
			keys["Gamma"],
		}))
	})
})

// orderRoute is an in-memory retrieve route that filters, sorts, and rejects requests
// as the API routes do. It returns no entries until a spec grants access.
type orderRoute struct {
	entries []Named[uuid.UUID]
	granted bool
}

func (r *orderRoute) create(_ SpecContext, name string) uuid.UUID {
	key := uuid.New()
	r.entries = append(r.entries, Named[uuid.UUID]{Key: key, Name: name})
	return key
}

func (r *orderRoute) grant(SpecContext) { r.granted = true }

func (r *orderRoute) retrieve(
	_ SpecContext,
	q OrderQuery[uuid.UUID],
) ([]Named[uuid.UUID], error) {
	invalid := func(path, msg string) error {
		return validate.PathedError(errors.Wrap(validate.ErrValidation, msg), path)
	}
	if q.Field != "" && q.Field != "name" {
		return nil, invalid("order.field", `"`+q.Field+`" is not a field to sort by`)
	}
	if q.Field != "" && q.SearchTerm != "" {
		return nil, invalid("order", "a search sorts by relevance")
	}
	if q.SearchTerm != "" && q.After != nil {
		return nil, invalid("after", "a search cannot resume after a key")
	}
	if q.Field != "" && q.After != nil && q.AfterName == nil {
		return nil, invalid("after.name", "is required to resume an order by name")
	}
	compare := func(a, b Named[uuid.UUID]) int {
		if q.Field == "" {
			return bytes.Compare(a.Key[:], b.Key[:])
		}
		ak, bk := a.Key, b.Key
		slices.Reverse(ak[:])
		slices.Reverse(bk[:])
		c := cmp.Or(
			strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
			bytes.Compare(ak[:], bk[:]),
		)
		if q.Descending {
			return -c
		}
		return c
	}
	if !r.granted {
		return nil, nil
	}
	var res []Named[uuid.UUID]
	for _, e := range r.entries {
		if len(q.Names) > 0 && !slices.Contains(q.Names, e.Name) {
			continue
		}
		if !strings.Contains(e.Name, q.SearchTerm) {
			continue
		}
		if q.After != nil {
			after := Named[uuid.UUID]{Key: *q.After}
			if q.AfterName != nil {
				after.Name = *q.AfterName
			}
			if compare(e, after) <= 0 {
				continue
			}
		}
		res = append(res, e)
	}
	slices.SortFunc(res, compare)
	if q.Limit != nil && len(res) > int(*q.Limit) {
		res = res[:*q.Limit]
	}
	return res, nil
}

var _ = Describe("DescribeRetrieve", func() {
	var route *orderRoute
	BeforeEach(func() { route = &orderRoute{} })
	DescribeRetrieve(func() NameOrder[uuid.UUID] {
		return NameOrder[uuid.UUID]{
			Create:   route.create,
			Grant:    route.grant,
			Retrieve: route.retrieve,
		}
	})
})
