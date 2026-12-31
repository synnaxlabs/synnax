// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil opens secret services for tests.
package testutil

import (
	"context"
	"crypto/aes"
	"crypto/cipher"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/secret/grant"
	"github.com/synnaxlabs/x/testutil"
)

// CoreRack is the Core's rack of a service that OpenService opens, unless its configs
// set another.
const CoreRack rack.Key = 1

// NewCipher returns an AES-256-GCM cipher with random nonces under a new random key,
// the kind of cipher that secret.OpenCipher returns.
func NewCipher() cipher.AEAD {
	k := secret.NewEncryptionKey()
	return lo.Must(cipher.NewGCMWithRandomNonce(lo.Must(aes.NewCipher(k[:]))))
}

// OpenService opens a secret service on db with a new encryption key, along with the
// grant service it needs. cfgs override the defaults, such as the Core's rack and the
// secrets folder. The services close when the spec or container that opens them ends.
func OpenService(
	ctx context.Context,
	db *gorp.DB,
	cfgs ...secret.ServiceConfig,
) *secret.Service {
	ginkgo.GinkgoHelper()
	grants := testutil.MustOpen(grant.OpenService(ctx, grant.ServiceConfig{DB: db}))
	return testutil.MustOpen(secret.OpenService(ctx, append([]secret.ServiceConfig{{
		DB:            db,
		Grant:         grants,
		EncryptionKey: secret.NewEncryptionKey(),
		Rack:          CoreRack,
	}}, cfgs...)...))
}

// Redirected runs write in a transaction of db that it rolls back. It returns the
// records whose secrets the change of write to changed redirects, when d is the
// destination of changed and no other table declares one.
func Redirected(
	ctx context.Context,
	db *gorp.DB,
	d secret.Destination,
	changed resource.ID,
	write func(tx gorp.Tx) error,
) []resource.ID {
	ginkgo.GinkgoHelper()
	refs := db.References(string(resource.TypeSecret))
	destinations := make([]secret.Destination, 0, len(refs)+1)
	destinations = append(destinations, d)
	for _, ref := range refs {
		destinations = append(destinations, secret.NoDestination(ref.ID.Table))
	}
	redirects := testutil.MustSucceed(secret.Redirects(db, destinations...))
	tx := db.OpenTx()
	defer func() { gomega.Expect(tx.Close()).To(gomega.Succeed()) }()
	gomega.Expect(write(tx)).To(gomega.Succeed())
	holders := testutil.MustSucceed(redirects(
		ctx, tx, gorp.Target{Table: string(changed.Type), Key: changed.Key},
	))
	return lo.Map(holders, func(t gorp.Target, _ int) resource.ID {
		return resource.ID{Type: resource.Type(t.Table), Key: t.Key}
	})
}
