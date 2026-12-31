// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd_test

import (
	"context"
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

func TestICD(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "ICD Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db    *gorp.DB
	svc   *icd.Service
	enums *enumeration.Service
	// holders is a table whose records use ICDs.
	holders *gorp.Table[string, *holder]
	tx      gorp.Tx
)

var (
	_ = BeforeSuite(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		db = openDB()
		svc, enums = openService(ctx, db, imex.NewService())
		holders = openHolders(ctx, db)
	})
	_ = BeforeEach(func() { tx = DeferClose(db.OpenTx()) })
)

// openDB returns a running in-memory DB that closes when its spec or suite ends.
func openDB() *gorp.DB {
	GinkgoHelper()
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	return db
}

// openService opens a Service on db, and the enumeration service it links, that close
// when their spec or suite ends.
func openService(
	ctx context.Context,
	db *gorp.DB,
	registry *imex.Service,
) (*icd.Service, *enumeration.Service) {
	GinkgoHelper()
	enums := MustOpen(enumeration.OpenService(ctx, enumeration.ServiceConfig{DB: db}))
	return MustOpen(icd.OpenService(ctx, icd.ServiceConfig{
		DB:          db,
		ImEx:        registry,
		Enumeration: enums,
		Scale:       MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
	})), enums
}

// retrieveICD returns the ICD with the key that s reads from snap.
func retrieveICD(
	ctx context.Context,
	s *icd.Service,
	snap gorp.Snapshot,
	key icd.Key,
) icd.ICD {
	GinkgoHelper()
	var res icd.ICD
	Expect(s.NewRetrieve().Where(icd.MatchKeys(key)).Entry(&res).Exec(ctx, snap)).
		To(Succeed())
	return res
}
