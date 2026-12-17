// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package start_test

import (
	"context"
	"path/filepath"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/synnax/pkg/version"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// storeArgon2idUser stores a user named hari with an Argon2id password hash in the
// data folder dir of a stopped Core.
func storeArgon2idUser(ctx context.Context, dir string) {
	GinkgoHelper()
	layer := MustSucceed(storage.OpenLayer(
		ctx,
		storage.LayerConfig{Dirname: dir, Version: version.Get()},
	))
	secretsKey := MustSucceed(secret.LoadEncryptionKey(
		alamos.Instrumentation{},
		filepath.Join(dir, "secrets.key"),
	))
	aead := MustSucceed(secret.OpenCipher(
		ctx,
		layer.Gorp,
		secretsKey,
		"sy_password_data_key",
	))
	key := uuid.New()
	hash := []byte("$argon2id$v=19$m=8,t=1,p=1$c2FsdA$a2V5")
	Expect(gorp.WrapWriter[password.Key, *password.Password](layer.Gorp).Set(
		ctx,
		&password.Password{
			Key:      key,
			Subject:  user.User{Key: uuid.New()}.ResourceID(),
			Username: "hari",
			Hash:     aead.Seal(nil, nil, hash, key[:]),
		},
	)).To(Succeed())
	Expect(layer.Close(ctx)).To(Succeed())
}

// runWithArgon2idUser starts and stops a Core to make its data, stores a user with an
// Argon2id hash, then starts the Core again with --fips set to fips, when fips is not
// nil, and with cfgs. It returns the logs of the second
// start once the Core serves clients, and stops the Core when the spec ends.
func runWithArgon2idUser(
	ctx SpecContext,
	fips *bool,
	cfgs ...start.CoreConfig,
) *observer.ObservedLogs {
	GinkgoHelper()
	data := configureCore()
	viper.Set(start.FlagMem, false)
	first := newCore()
	errs := runCore(ctx, first)
	Eventually(first.Ready()).WithTimeout(startTimeout).Should(BeClosed())
	first.Stop()
	Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
	storeArgon2idUser(ctx, data)
	if fips != nil {
		viper.Set(start.FlagFIPS, *fips)
	}

	core, logs := observer.New(zapcore.InfoLevel)
	logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
		ZapLogger: zap.New(core),
	}))
	ins := alamos.New("start", alamos.WithLogger(logger))
	cfg := MustSucceed(start.GetCoreConfigFromViper(ins, ""))
	second := MustSucceed(start.New(append([]start.CoreConfig{cfg}, cfgs...)...))
	errs = runCore(ctx, second)
	Eventually(second.Ready()).WithTimeout(startTimeout).Should(BeClosed())
	DeferCleanup(func() {
		second.Stop()
		Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
	})
	return logs
}

const userWarning = "the next release will refuse this user in FIPS mode"

var _ = Describe("Refusal warnings", func() {
	It("Should start with --fips and name a user with an Argon2id hash", func(
		ctx SpecContext,
	) {
		logs := runWithArgon2idUser(ctx, new(true), start.WithSystemFIPS(false))
		entries := logs.FilterMessage(userWarning).All()
		Expect(entries).To(HaveLen(1))
		Expect(entries[0].ContextMap()).To(HaveKeyWithValue("name", "hari"))
	})

	It("Should not name the user in the normal mode", func(ctx SpecContext) {
		logs := runWithArgon2idUser(ctx, nil, start.WithSystemFIPS(false))
		Expect(logs.FilterMessage(userWarning).All()).To(BeEmpty())
		Expect(logs.FilterMessageSnippet("--fips=false").All()).To(BeEmpty())
	})

	It("Should warn about --fips=false on a system in FIPS mode", func(
		ctx SpecContext,
	) {
		logs := runWithArgon2idUser(ctx, new(false), start.WithSystemFIPS(true))
		Expect(logs.FilterMessageSnippet("will not start with --fips=false").All()).
			To(HaveLen(1))
		Expect(logs.FilterMessage(userWarning).All()).To(HaveLen(1))
	})
})
