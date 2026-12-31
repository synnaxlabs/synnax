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
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	namedcolor "github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

func TestSymbol(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Schematic Symbol Suite", SuiteConfig())
}

var (
	db         *gorp.DB
	proj       project.Project
	projectSvc *project.Service
	svc        *symbol.Service
	imexSvc    *imex.Service
	groupSvc   *group.Service
	enumSvc    *enumeration.Service
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	db = DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	groupSvc = channeltestutil.OpenGroups(ctx, db)
	imexSvc = imex.NewService()
	projectSvc = MustOpen(project.OpenService(ctx, project.ServiceConfig{
		DB: db,
	}))
	enumSvc = MustOpen(enumeration.OpenService(ctx, enumeration.ServiceConfig{DB: db}))
	svc = MustOpen(symbol.OpenService(ctx, symbol.ServiceConfig{
		DB:            db,
		Group:         groupSvc,
		ImEx:          imexSvc,
		Enumeration:   enumSvc,
		RemoveOrphans: noOrphans,
	}))
})

// Each spec gets a project of its own, because a name is unique in its project.
var _ = BeforeEach(func(ctx SpecContext) {
	proj = project.Project{Name: uuid.New().String()}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return projectSvc.NewWriter(tx).Create(ctx, &proj)
	})).To(Succeed())
}, OncePerOrdered)

var _ = ShouldNotLeakGoroutinesPerSpec()

// svg returns a drawing of markup.
func svg(markup string) symbol.Drawing {
	return symbol.Drawing{Variant: symbol.SVGDrawing{Markup: markup}}
}

// colorPaint returns a paint of the color that hex names.
func colorPaint(hex string) symbol.Paint {
	GinkgoHelper()
	return symbol.Paint{Variant: symbol.ColorPaint{Value: namedcolor.Ref{
		Variant: namedcolor.FixedRef{Value: MustSucceed(color.Parse(hex))},
	}}}
}

// noOrphans removes no node binding, as no schematic draws a symbol.
func noOrphans(context.Context, gorp.Tx, symbol.Symbol) error { return nil }
