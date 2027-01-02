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
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

// Names holds the parts of a service with named records that the name specs use.
type Names[K gorp.Key, E gorp.Entry[K]] struct {
	// DB is the database that the service stores its records in.
	DB *gorp.DB
	// Kind names a record as the refusal of a taken name does, such as "a line plot".
	Kind string
	// New returns a record with a new key and the given name. The records that New
	// returns share one place.
	New func(name string) E
	// Name returns the name of e.
	Name func(e E) string
	// Create creates e in tx through a writer of the service with renameIfTaken.
	Create func(ctx context.Context, tx gorp.Tx, e E, renameIfTaken bool) error
	// Rename gives e the name in tx. Nil for a service whose records keep their names.
	Rename func(ctx context.Context, tx gorp.Tx, e E, name string) error
	// NumberDuplicateNames is the method of the service. Nil for a service whose
	// records had unique names from their first release.
	NumberDuplicateNames func(ctx context.Context, tx gorp.Tx) ([]group.Rename, error)
	// SharedNames is true for a service that lets two records have one name.
	SharedNames bool
	// AnyName is true for a service whose records do not follow the rule of
	// resource.Name.
	AnyName bool
}

// nameRule is the text of the error of a name that breaks the rule of resource.Name.
const nameRule = "Name must contain text and must not start or end with a space"

// itKeepsNamesUnique adds the specs of DescribeNames for a taken name. current returns
// the names, the transaction, and the free name of the running spec.
func itKeepsNamesUnique[K gorp.Key, E gorp.Entry[K]](
	current func() (Names[K, E], gorp.Tx, string),
) {
	ginkgo.GinkgoHelper()
	skipShared := func() {
		if n, _, _ := current(); n.SharedNames {
			ginkgo.Skip("two records can have one name")
		}
	}

	ginkgo.It("Should refuse a create with a taken name", func(
		ctx ginkgo.SpecContext,
	) {
		skipShared()
		n, tx, name := current()
		gomega.Expect(n.Create(ctx, tx, n.New(name), false)).To(gomega.Succeed())
		gomega.Expect(n.Create(ctx, tx, n.New(name), false)).To(n.refuse(name))
	})

	ginkgo.It("Should number a taken name for a writer that can rename", func(
		ctx ginkgo.SpecContext,
	) {
		skipShared()
		n, tx, name := current()
		first, second := n.New(name), n.New(name)
		gomega.Expect(n.Create(ctx, tx, first, true)).To(gomega.Succeed())
		gomega.Expect(n.Create(ctx, tx, second, true)).To(gomega.Succeed())
		gomega.Expect(n.Name(first)).To(gomega.Equal(name))
		gomega.Expect(n.Name(second)).To(gomega.Equal(name + " (1)"))
	})

	ginkgo.It("Should refuse a rename to a taken name", func(
		ctx ginkgo.SpecContext,
	) {
		skipShared()
		n, tx, name := current()
		if n.Rename == nil {
			ginkgo.Skip("the records keep their names")
		}
		other := n.New(name + " B")
		gomega.Expect(n.Create(ctx, tx, n.New(name), false)).To(gomega.Succeed())
		gomega.Expect(n.Create(ctx, tx, other, false)).To(gomega.Succeed())
		gomega.Expect(n.Rename(ctx, tx, other, name)).To(n.refuse(name))
		gomega.Expect(n.Rename(ctx, tx, other, name+" C")).To(gomega.Succeed())
	})

	ginkgo.It("Should number the stored duplicates of an older release", func(
		ctx ginkgo.SpecContext,
	) {
		n, tx, name := current()
		if n.NumberDuplicateNames == nil {
			ginkgo.Skip("no release stored two records with one name")
		}
		n.expectNumbered(ctx, tx, name)
	})
}

// DescribeNames describes the names of the records of a service. names runs before each
// spec, after the suite setup. The specs commit nothing.
func DescribeNames[K gorp.Key, E gorp.Entry[K]](
	names func(ctx ginkgo.SpecContext) Names[K, E],
) bool {
	ginkgo.GinkgoHelper()
	return ginkgo.Describe("Names", func() {
		var (
			n    Names[K, E]
			tx   gorp.Tx
			name string
		)
		ginkgo.BeforeEach(func(ctx ginkgo.SpecContext) {
			n = names(ctx)
			tx = testutil.DeferClose(n.DB.OpenTx())
			name = "Overview " + uuid.New().String()
		})
		itKeepsNamesUnique(func() (Names[K, E], gorp.Tx, string) {
			return n, tx, name
		})

		ginkgo.DescribeTable("Should refuse a name that breaks the rule of names",
			func(ctx ginkgo.SpecContext, format, message string) {
				if n.AnyName {
					ginkgo.Skip("the records take any name")
				}
				bad := strings.ReplaceAll(format, "Tank", name)
				refused := gomega.SatisfyAll(
					gomega.MatchError(validate.ErrValidation),
					gomega.MatchError(gomega.ContainSubstring("name: "+message)),
				)
				gomega.Expect(n.Create(ctx, tx, n.New(bad), false)).To(refused)
				if n.Rename == nil {
					return
				}
				e := n.New(name)
				gomega.Expect(n.Create(ctx, tx, e, false)).To(gomega.Succeed())
				gomega.Expect(n.Rename(ctx, tx, e, bad)).To(refused)
			},
			ginkgo.Entry("empty", "", "required"),
			ginkgo.Entry("only spaces", "  ", nameRule),
			ginkgo.Entry("a space at the start", " Tank", nameRule),
			ginkgo.Entry("a space at the end", "Tank ", nameRule),
			ginkgo.Entry("a tab", "Tank\t", nameRule),
			ginkgo.Entry("a non-breaking space", "\u00A0Tank", nameRule),
		)

		ginkgo.It("Should accept a name with spaces inside", func(
			ctx ginkgo.SpecContext,
		) {
			gomega.Expect(n.Create(ctx, tx, n.New(name+"  1"), false)).
				To(gomega.Succeed())
		})
	})
}

// refuse matches the error of a write that gives a record the taken name.
func (n Names[K, E]) refuse(name string) gomega.OmegaMatcher {
	return gomega.SatisfyAll(
		gomega.MatchError(validate.ErrValidation),
		gomega.MatchError(gomega.ContainSubstring(
			"name: %s named %s already exists", n.Kind, name,
		)),
	)
}

// expectNumbered stores two records with name and one with another name, and expects
// NumberDuplicateNames to rename only one of the two, once.
func (n Names[K, E]) expectNumbered(ctx context.Context, tx gorp.Tx, name string) {
	ginkgo.GinkgoHelper()
	// A write past the table runs no check, as v0.62 ran none.
	gomega.Expect(gorp.WrapWriter[K, E](tx).
		Set(ctx, n.New(name), n.New(name), n.New(name+" B")),
	).To(gomega.Succeed())
	moved := make(map[string]string)
	for _, r := range testutil.MustSucceed(n.NumberDuplicateNames(ctx, tx)) {
		moved[r.From] = r.To
	}
	gomega.Expect(moved).To(gomega.HaveKeyWithValue(name, name+" (1)"))
	gomega.Expect(moved).ToNot(gomega.HaveKey(name + " B"))
	gomega.Expect(n.NumberDuplicateNames(ctx, tx)).To(gomega.BeEmpty())
}

// DescribeNameMigration describes migration, which corrects the stored names that break
// the rule of resource.Name. kind starts the name that a record with a blank name gets.
// newRecord returns a record with a new key and the given name, and nameOf returns the
// name of a record.
func DescribeNameMigration[K gorp.Key, E gorp.Entry[K]](
	migration gorp.Migration,
	kind string,
	newRecord func(name string) E,
	nameOf func(e E) string,
) bool {
	ginkgo.GinkgoHelper()
	return ginkgo.Describe("NameMigration", func() {
		ginkgo.DescribeTable("Should correct a stored name", func(
			ctx ginkgo.SpecContext, stored, expected string,
		) {
			db := testutil.DeferClose(gorp.Wrap(memkv.New()))
			testutil.StartRun(db.Run)
			tx := testutil.DeferClose(db.OpenTx())
			e := newRecord(stored)
			// A write past the table runs no check, as v0.62 ran none.
			gomega.Expect(gorp.WrapWriter[K, E](tx).Set(ctx, e)).To(gomega.Succeed())
			gomega.Expect(migration.Run(ctx, tx, alamos.Instrumentation{})).
				To(gomega.Succeed())
			if expected == "" {
				expected = kind + " " + gorp.FormatKey(e.GorpKey())[:8]
			}
			reader := gorp.WrapReader[K, E](tx)
			got := testutil.MustSucceed(reader.Get(ctx, e.GorpKey()))
			gomega.Expect(nameOf(got)).To(gomega.Equal(expected))
		},
			ginkgo.Entry("only spaces", "  ", ""),
			ginkgo.Entry("spaces at the ends", " Tank ", "Tank"),
			ginkgo.Entry("spaces inside", "Tank  1", "Tank  1"),
		)
	})
}
