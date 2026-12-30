// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package core_test

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/core"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/hookkv"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ServiceConfig", func() {
	var valid core.ServiceConfig
	BeforeEach(func() {
		valid = core.ServiceConfig{
			DB:      DeferClose(gorp.Wrap(memkv.New())),
			Storage: &storage.Layer{},
			Key:     uuid.New(),
		}
	})

	It("Should accept a config with a database, a storage layer, and a key", func() {
		Expect(valid.Validate()).To(Succeed())
	})

	DescribeTable("Should refuse a config with no",
		func(unset func(*core.ServiceConfig), field string) {
			unset(&valid)
			Expect(valid.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			))
		},
		Entry("database", func(c *core.ServiceConfig) { c.DB = nil }, "db"),
		Entry("storage", func(c *core.ServiceConfig) { c.Storage = nil }, "storage"),
		Entry("key", func(c *core.ServiceConfig) { c.Key = uuid.Nil() }, "key"),
	)

	It("Should take the fields that the other config sets", func() {
		other := core.ServiceConfig{Key: uuid.New()}
		Expect(valid.Override(other)).To(Equal(core.ServiceConfig{
			DB:      valid.DB,
			Storage: valid.Storage,
			Key:     other.Key,
		}))
		Expect(valid.Override(core.ServiceConfig{})).To(Equal(valid))
	})
})

var _ = Describe("Service", func() {
	var (
		db  *gorp.DB
		cfg core.ServiceConfig
		svc *core.Service
	)
	BeforeEach(func(ctx SpecContext) {
		store := DeferClose(storagetestutil.OpenLayer(ctx))
		db = store.Gorp
		cfg = core.ServiceConfig{DB: db, Storage: store.Layer, Key: uuid.New()}
		svc = MustOpen(core.OpenService(ctx, cfg))
	})
	rename := func(ctx context.Context, name string) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Rename(ctx, name)
		})
	}

	It("Should not open with an invalid config", func(ctx SpecContext) {
		Expect(core.OpenService(ctx, core.ServiceConfig{})).Error().
			To(MatchError(validate.ErrValidation))
	})

	It("Should have no name before anyone names the Core", func(ctx SpecContext) {
		name, ok := MustSucceed2(svc.Name(ctx, db))
		Expect(name).To(BeEmpty())
		Expect(ok).To(BeFalse())
	})

	It("Should return the error of a read that fails", func(ctx SpecContext) {
		store := hookkv.New()
		db := DeferClose(gorp.Wrap(store))
		svc := MustOpen(core.OpenService(ctx, core.ServiceConfig{
			DB:      db,
			Storage: &storage.Layer{},
			Key:     uuid.New(),
		}))
		tx := DeferClose(db.OpenTx())
		errRead := errors.New("the disk is gone")
		DeferCleanup(store.FailOp(hookkv.OpGet, nil, errRead))
		Expect(svc.Name(ctx, tx)).Error().To(MatchError(errRead))
	})

	It("Should return the last name that the Core was given", func(ctx SpecContext) {
		Expect(rename(ctx, "Core A")).To(Succeed())
		Expect(rename(ctx, "Core B")).To(Succeed())
		name, ok := MustSucceed2(svc.Name(ctx, db))
		Expect(name).To(Equal("Core B"))
		Expect(ok).To(BeTrue())
	})

	It("Should keep the name when the service opens again", func(ctx SpecContext) {
		Expect(rename(ctx, "Core A")).To(Succeed())
		name, ok := MustSucceed2(MustOpen(core.OpenService(ctx, cfg)).Name(ctx, db))
		Expect(name).To(Equal("Core A"))
		Expect(ok).To(BeTrue())
	})

	DescribeTable("Should refuse a name that is",
		func(ctx SpecContext, name string) {
			Expect(rename(ctx, "Core A")).To(Succeed())
			Expect(rename(ctx, name)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("name")),
			))
			stored, _ := MustSucceed2(svc.Name(ctx, db))
			Expect(stored).To(Equal("Core A"))
		},
		Entry("empty", ""),
		Entry("too long", strings.Repeat("a", 257)),
	)

	It("Should keep the key of its store, which no other store has", func(
		ctx SpecContext,
	) {
		other := DeferClose(storagetestutil.OpenLayer(ctx))
		empty := MustOpen(core.OpenService(ctx, core.ServiceConfig{
			DB: other.Gorp, Storage: other.Layer, Key: cfg.Key,
		}))
		Expect(svc.Store()).To(MatchRegexp("^[0-9a-f]{16}$"))
		Expect(MustOpen(core.OpenService(ctx, cfg)).Store()).To(Equal(svc.Store()))
		Expect(empty.Store()).ToNot(Equal(svc.Store()))
	})

	It("Should write a backup that holds the key-value store", func(ctx SpecContext) {
		var archive bytes.Buffer
		Expect(svc.WriteBackup(ctx, &archive)).To(Succeed())
		var names []string
		for r := tar.NewReader(&archive); ; {
			header, err := r.Next()
			if err == io.EOF {
				break
			}
			Expect(err).ToNot(HaveOccurred())
			names = append(names, header.Name)
		}
		Expect(names).To(ContainElement(HavePrefix("kv/MANIFEST-")))
	})
})
