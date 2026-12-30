// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resource_test

import (
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/kv"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

type named struct {
	Key  string
	Name string
}

func (n *named) GorpKey() string { return n.Key }

var _ = Describe("NewNameMigration", func() {
	open := func(ctx SpecContext, stored ...*named) *gorp.DB {
		GinkgoHelper()
		db := DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		Expect(gorp.WrapWriter[string, *named](db).Set(ctx, stored...)).To(Succeed())
		return db
	}
	run := func(ctx SpecContext, db *gorp.DB) error {
		return gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:        db,
			Namespace: "named",
			Migrations: []gorp.Migration{resource.NewNameMigration[string](
				"Range",
				func(n *named) string { return n.Name },
				func(n *named, name string) { n.Name = name },
			)},
		})
	}
	migrate := func(ctx SpecContext, stored ...*named) []named {
		GinkgoHelper()
		db := open(ctx, stored...)
		Expect(run(ctx, db)).To(Succeed())
		var got []named
		Expect(gorp.BindValues(gorp.NewRetrieve[string, *named](), &got).
			Exec(ctx, db)).To(Succeed())
		return got
	}

	DescribeTable("Should correct the name", func(
		ctx SpecContext, name, expected string,
	) {
		Expect(migrate(ctx, &named{Key: "1a2b3c4d-0000", Name: name})).
			To(ConsistOf(named{Key: "1a2b3c4d-0000", Name: expected}))
	},
		Entry("empty", "", "Range 1a2b3c4d"),
		Entry("only spaces", "   ", "Range 1a2b3c4d"),
		Entry("only a non-breaking space", "\u00A0", "Range 1a2b3c4d"),
		Entry("a space at the start", " Tank", "Tank"),
		Entry("a space at the end", "Tank ", "Tank"),
		Entry("a tab and a line break", "\tTank\n", "Tank"),
		Entry("a non-breaking space at the end", "Tank\u00A0", "Tank"),
		Entry("spaces inside", "Tank  1", "Tank  1"),
	)

	DescribeTable("Should name a record after a key that is not a UUID", func(
		ctx SpecContext, key, expected string,
	) {
		Expect(migrate(ctx, &named{Key: key})).
			To(ConsistOf(named{Key: key, Name: expected}))
	},
		Entry("shorter than eight characters", "65538", "Range 65538"),
		Entry("with a space as the eighth character", "Chassis 1", "Range Chassis"),
		Entry("with a character of two bytes", "Café 1234", "Range Café 123"),
	)

	It("Should keep every record when two names become equal", func(ctx SpecContext) {
		Expect(migrate(
			ctx,
			&named{Key: "1", Name: "Tank"},
			&named{Key: "2", Name: "Tank "},
			&named{Key: "3", Name: "Pump"},
		)).To(ConsistOf(
			named{Key: "1", Name: "Tank"},
			named{Key: "2", Name: "Tank"},
			named{Key: "3", Name: "Pump"},
		))
	})

	It("Should fail on a record that it cannot read", func(ctx SpecContext) {
		db := open(ctx, &named{Key: "1", Name: "Tank "})
		iter := MustSucceed(db.OpenIterator(kv.IterPrefix(nil)))
		Expect(iter.First()).To(BeTrue())
		key := slices.Clone(iter.Key())
		Expect(iter.Close()).To(Succeed())
		Expect(db.Set(ctx, key, []byte{0xc1})).To(Succeed())
		Expect(run(ctx, db)).
			To(MatchError(ContainSubstring("read the names of Range records")))
	})
})
