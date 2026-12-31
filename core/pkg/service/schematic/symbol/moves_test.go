// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package symbol_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Moves", func() {
	var (
		db       *gorp.DB
		groups   *group.Service
		projects *project.Service
		svc      *symbol.Service
		proj     project.Project
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		groups = channeltestutil.OpenGroups(ctx, db)
		projects = MustOpen(
			project.OpenService(ctx, project.ServiceConfig{DB: db}),
		)
		svc = MustOpen(symbol.OpenService(ctx, symbol.ServiceConfig{
			DB:            db,
			Group:         groups,
			ImEx:          imex.NewService(),
			Enumeration:   openEnumerations(ctx, db),
			RemoveOrphans: noOrphans,
		}))
		proj = project.Project{Name: uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return projects.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
	})
	set := func(path string, value any) symbol.Action {
		return symbol.NewSetAction(
			symbol.SetPayload{Path: []string{path}, Value: value},
		)
	}
	remove := func(key string) symbol.Action {
		return symbol.NewRemoveAction(symbol.RemovePayload{Key: key})
	}
	create := func(name string, g *group.Key, p *project.Key) *symbol.Symbol {
		return &symbol.Symbol{
			Name:    name,
			Data:    symbol.Spec{Drawing: svg("<svg/>"), Scale: 1},
			Group:   g,
			Project: p,
		}
	}
	moves := func() svctestutil.Moves[
		symbol.Key, *symbol.Symbol, symbol.Action, symbol.Writer,
	] {
		return svctestutil.Moves[
			symbol.Key, *symbol.Symbol, symbol.Action, symbol.Writer,
		]{
			DB:        db,
			Groups:    groups,
			Projects:  projects,
			Project:   proj.Key,
			NewWriter: svc.NewWriter,
			New: func(name string, p project.Key) *symbol.Symbol {
				return create(name, nil, &p)
			},
			NewInGroup: func(
				name string,
				g group.Key,
				p *project.Key,
			) *symbol.Symbol {
				return create(name, &g, p)
			},
			Retrieve: func(
				ctx context.Context,
				snap gorp.Snapshot,
				key symbol.Key,
			) (*symbol.Symbol, error) {
				var s symbol.Symbol
				if err := svc.NewRetrieve().
					Where(symbol.MatchKeys(key)).
					Entry(&s).
					Exec(ctx, snap); err != nil {
					return nil, err
				}
				return &s, nil
			},
			Location: func(s *symbol.Symbol) (*group.Key, *project.Key) {
				return s.Group, s.Project
			},
			SetGroup:   func(g group.Key) symbol.Action { return set("group", g) },
			SetProject: func(p project.Key) symbol.Action { return set("project", p) },
			SetName:    func(name string) symbol.Action { return set("name", name) },
			Resource:   resource.TypeSchematicSymbol,
			HasGroup: func(
				ctx context.Context,
				snap gorp.Snapshot,
				keys []symbol.Key,
				grouped bool,
			) ([]*symbol.Symbol, error) {
				var symbols []symbol.Symbol
				err := svc.NewRetrieve().
					Where(symbol.MatchKeys(keys...)).
					Where(symbol.MatchHasGroup(grouped)).
					Entries(&symbols).
					Exec(ctx, snap)
				return lo.ToSlicePtr(symbols), err
			},
			OnAction:      svc.Actions().OnChange,
			MoveGroups:    svc.MoveGroups,
			RemoveGroup:   remove("group"),
			RemoveProject: remove("project"),
		}
	}

	svctestutil.DescribeAppliedMoves("symbol", "symbols", moves)
	svctestutil.ItKeepsConcurrentMoves("symbol", moves)
})
