// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v3_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	servicecolor "github.com/synnaxlabs/synnax/pkg/service/color/versions/v0"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	v3 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v3"
	ranger "github.com/synnaxlabs/synnax/pkg/service/ranger/versions"
	rangerv2 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	colorv0 "github.com/synnaxlabs/x/color/versions/v0"
	color "github.com/synnaxlabs/x/color/versions/v2"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

type vis struct {
	Key     uuid.UUID
	Name    string
	Project *uuid.UUID
	Range   *uuid.UUID
}

func (v vis) GorpKey() uuid.UUID { return v.Key }

func parentOf(from, to resource.ID) ontology.Relationship {
	return ontology.Relationship{
		From: from,
		Type: ontology.RelationshipTypeParentOf,
		To:   to,
	}
}

func visID(k uuid.UUID) resource.ID {
	return resource.ID{Type: resource.TypeSchematic, Key: k.String()}
}

func retrieveAll[
	K gorp.Key,
	T any,
	E interface {
		*T
		gorp.Entry[K]
	},
](ctx context.Context, db *gorp.DB) []T {
	GinkgoHelper()
	var out []T
	Expect(gorp.BindValues(gorp.NewRetrieve[K, E](), &out).Exec(ctx, db)).
		To(Or(Succeed(), MatchError(query.ErrNotFound)))
	return out
}

var _ = Describe("OwnersMigration", func() {
	var (
		db       *gorp.DB
		logs     *observer.ObservedLogs
		proj     = uuid.New()
		rng      = uuid.New()
		projID   = resource.ID{Type: resource.TypeProject, Key: proj.String()}
		rngID    = resource.ID{Type: resource.TypeRange, Key: rng.String()}
		current  = uuid.New()
		curID    = resource.ID{Type: resource.TypeRange, Key: current.String()}
		inCur    = uuid.New()
		missing  = resource.ID{Type: resource.TypeProject, Key: uuid.New().String()}
		gone     = resource.ID{Type: resource.TypeRange, Key: uuid.New().String()}
		owned    = uuid.New()
		snapshot = uuid.New()
		both     = uuid.New()
		dangling = uuid.New()
		fallback = uuid.New()
		lost     = uuid.New()
		orphan   = uuid.New()
		logID    = resource.ID{Type: resource.TypeLog, Key: uuid.New().String()}
	)

	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		entries := []vis{
			{Key: owned},
			{Key: snapshot},
			{Key: inCur},
			{Key: both},
			{Key: dangling, Name: "Dangling"},
			{Key: fallback},
			{Key: lost, Name: "Lost"},
			{Key: orphan, Name: "Orphan"},
		}
		Expect(
			gorp.NewCreate[uuid.UUID, *vis]().Entries(new(lo.ToSlicePtr(entries))).
				Exec(ctx, db),
		).
			To(Succeed())
		rels := []ontology.Relationship{
			parentOf(projID, visID(owned)),
			parentOf(rngID, visID(snapshot)),
			parentOf(curID, visID(inCur)),
			parentOf(rngID, visID(both)),
			parentOf(projID, visID(both)),
			parentOf(missing, visID(dangling)),
			parentOf(missing, visID(fallback)),
			parentOf(rngID, visID(fallback)),
			parentOf(gone, visID(lost)),
			parentOf(visID(orphan), logID),
			parentOf(projID, logID),
		}
		Expect(gorp.NewCreate[string, *ontology.Relationship]().
			Entries(new(lo.ToSlicePtr(rels))).
			Exec(ctx, db)).To(Succeed())
		resources := []ontology.Resource{{ID: visID(owned)}, {ID: visID(orphan)}}
		Expect(gorp.NewCreate[string, *ontology.Resource]().
			Entries(new(lo.ToSlicePtr(resources))).
			Exec(ctx, db)).To(Succeed())
		Expect(gorp.NewCreate[v3.Key, *v3.Project]().
			Entry(&v3.Project{Key: proj, Name: "Project"}).
			Exec(ctx, db)).To(Succeed())
		Expect(gorp.NewCreate[rangerv2.Key, *rangerv2.Range]().
			Entry(&rangerv2.Range{
				Key:   rng,
				Name:  "Range",
				Color: &colorv0.Color{R: 1, A: 0.5},
			}).
			Exec(ctx, db)).To(Succeed())
		Expect(gorp.NewCreate[ranger.Key, *ranger.Range]().
			Entry(&ranger.Range{
				Key:  current,
				Name: "Current Range",
				Color: &servicecolor.Ref{
					Variant: servicecolor.FixedRef{Value: color.Color{R: 1, A: 128}},
				},
			}).
			Exec(ctx, db)).To(Succeed())
		var core zapcore.Core
		core, logs = observer.New(zapcore.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
			DB:              db,
			Namespace:       "vis",
			Migrations: []gorp.Migration{
				v3.NewOwnersMigration(v3.OwnersConfig[uuid.UUID, *vis]{
					Name:   "owners",
					Type:   resource.TypeSchematic,
					Owned:  func(v *vis) bool { return v.Project != nil || v.Range != nil },
					NameOf: func(v *vis) string { return v.Name },
					SetOwner: func(v *vis, p, r *uuid.UUID) {
						v.Project, v.Range = p, r
					},
				}),
			},
		})).To(Succeed())
	})

	byKey := func(ctx context.Context) map[uuid.UUID]vis {
		GinkgoHelper()
		out := make(map[uuid.UUID]vis)
		for _, v := range retrieveAll[uuid.UUID, vis](ctx, db) {
			out[v.Key] = v
		}
		return out
	}

	DescribeTable("Should set the owner from the parent edge", func(
		ctx SpecContext,
		key *uuid.UUID,
		project *uuid.UUID,
		rng *uuid.UUID,
	) {
		Expect(byKey(ctx)).To(HaveKeyWithValue(*key, vis{
			Key:     *key,
			Project: project,
			Range:   rng,
		}))
	},
		Entry("a visualization under a project", &owned, &proj, nil),
		Entry("a visualization under a range stored in the v2 shape", &snapshot, nil,
			&rng),
		Entry("a visualization under a range stored in the current shape", &inCur,
			nil, &current),
		Entry("a visualization under both a project and a range", &both, &proj, nil),
		Entry("a visualization under a missing project and a range", &fallback, nil,
			&rng),
	)

	It("Should delete a visualization with no stored owner", func(ctx SpecContext) {
		Expect(byKey(ctx)).ToNot(HaveKey(orphan))
		Expect(byKey(ctx)).ToNot(HaveKey(dangling))
		Expect(byKey(ctx)).ToNot(HaveKey(lost))
	})

	It("Should log a warning for each deleted visualization", func() {
		deleted := func(k uuid.UUID, name string) map[string]any {
			return map[string]any{
				"type": string(resource.TypeSchematic),
				"key":  k.String(),
				"name": name,
			}
		}
		logged := logs.FilterMessage(
			"deleted a visualization with no project or range",
		).All()
		got := make([]map[string]any, len(logged))
		for i, e := range logged {
			got[i] = e.ContextMap()
		}
		Expect(got).To(ConsistOf(
			deleted(orphan, "Orphan"),
			deleted(dangling, "Dangling"),
			deleted(lost, "Lost"),
		))
	})

	It("Should delete the ontology resource of a deleted visualization", func(
		ctx SpecContext,
	) {
		Expect(retrieveAll[string, ontology.Resource](ctx, db)).To(ConsistOf(
			ontology.Resource{ID: visID(owned)},
		))
	})

	It(
		"Should delete the converted edges and the edges of deleted visualizations",
		func(ctx SpecContext) {
			Expect(retrieveAll[string, ontology.Relationship](ctx, db)).To(ConsistOf(
				parentOf(projID, logID),
			))
		},
	)
})
