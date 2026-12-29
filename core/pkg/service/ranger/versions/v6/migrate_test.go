// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v6_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	color "github.com/synnaxlabs/synnax/pkg/service/color/versions/v0"
	v5 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v5"
	v6 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v6"
	xcolor "github.com/synnaxlabs/x/color/versions/v2"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Migration", func() {
	It("Should keep each field of a range and give it no origin", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		var (
			key, parent, label = uuid.New(), uuid.New(), uuid.New()
			timeRange          = telem.TimeRange{Start: 1, End: 2}
			red                = &color.Ref{Variant: color.FixedRef{
				Value: xcolor.Color{R: 255, A: 255},
			}}
			hash = "0123456789abcdef0123456789abcdef01234567"
		)
		Expect(gorp.WrapWriter[v5.Key, *v5.Range](db).Set(ctx, &v5.Range{
			Key:       key,
			Name:      "Hot fire",
			TimeRange: timeRange,
			Color:     red,
			Labels:    []uuid.UUID{label},
			Parent:    &parent,
			Configuration: &v5.Configuration{
				Time: 3, Commits: []v5.UnitCommit{{Hash: hash}},
			},
		})).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			Instrumentation: alamos.New("test"),
			DB:              db,
			Namespace:       "range",
			Migrations:      []gorp.Migration{v6.Migration},
		})).To(Succeed())
		var got v6.Range
		Expect(gorp.BindValue(gorp.NewRetrieve[v6.Key, *v6.Range]().
			Where(gorp.MatchKeys[v6.Key, *v6.Range](key)), &got).
			Exec(ctx, db)).To(Succeed())
		Expect(got).To(Equal(v6.Range{
			Key:       key,
			Name:      "Hot fire",
			TimeRange: timeRange,
			Color:     red,
			Labels:    []uuid.UUID{label},
			Parent:    &parent,
			Configuration: &v6.Configuration{
				Time: 3, Commits: []v6.UnitCommit{{Hash: hash}},
			},
		}))
	})
})
