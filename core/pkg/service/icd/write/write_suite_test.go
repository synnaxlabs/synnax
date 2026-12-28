// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

func TestWrite(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Write Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db     *gorp.DB
	enums  *enumeration.Service
	icdSvc *icd.Service
)

var _ = BeforeEach(func(ctx SpecContext) {
	db = DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	enums = MustOpen(enumeration.OpenService(ctx, enumeration.ServiceConfig{DB: db}))
	icdSvc = MustOpen(icd.OpenService(ctx, icd.ServiceConfig{
		DB:          db,
		ImEx:        imex.NewService(),
		Enumeration: enums,
		Scale:       MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
	}))
})
