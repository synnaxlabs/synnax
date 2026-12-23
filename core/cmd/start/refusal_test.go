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
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/synnax/pkg/version"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// storeArgon2idUser stores a user named hari with an Argon2id password hash in the
// data folder dir of a stopped Core. With unreadable, it also stores a password whose
// hash does not decrypt.
func storeArgon2idUser(ctx context.Context, dir string, unreadable bool) {
	GinkgoHelper()
	layer := MustSucceed(storage.OpenLayer(
		ctx,
		storage.LayerConfig{
			Dirname:     dir,
			Version:     version.Get(),
			LogFileSize: LogFileSize,
		},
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
	if unreadable {
		Expect(gorp.WrapWriter[password.Key, *password.Password](layer.Gorp).Set(
			ctx,
			&password.Password{
				Key:      uuid.New(),
				Subject:  user.User{Key: uuid.New()}.ResourceID(),
				Username: "unreadable",
				Hash:     []byte("not sealed"),
			},
		)).To(Succeed())
	}
	Expect(layer.Close(ctx)).To(Succeed())
}

// runWithArgon2idUser starts and stops a Core to make its data, stores a user with an
// Argon2id hash (and an unreadable password with unreadable), then starts the Core
// again with --fips set to fips, when fips is not nil, and with cfgs. Once the Core
// serves clients, it returns the logs of the second start and a function that stops
// the Core, which the spec calls before it ends.
func runWithArgon2idUser(
	ctx SpecContext,
	fips *bool,
	unreadable bool,
	cfgs ...start.CoreConfig,
) (*observer.ObservedLogs, func()) {
	GinkgoHelper()
	data := configureCore()
	viper.Set(start.FlagMem, false)
	first := newCore()
	errs := runCore(ctx, first)
	Eventually(first.Ready()).WithTimeout(startTimeout).Should(BeClosed())
	first.Stop()
	Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
	storeArgon2idUser(ctx, data, unreadable)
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
	return logs, func() {
		GinkgoHelper()
		second.Stop()
		Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
	}
}

const userWarning = "the next release will refuse this user in FIPS mode"

var _ = Describe("Refusal warnings", func() {
	It("Should start with --fips and name a user with an Argon2id hash", func(
		ctx SpecContext,
	) {
		logs, stop := runWithArgon2idUser(ctx, new(true), false)
		entries := logs.FilterMessage(userWarning).All()
		stop()
		Expect(entries).To(HaveLen(1))
		Expect(entries[0].ContextMap()).To(HaveKeyWithValue("name", "hari"))
	})

	It("Should not name the user in the normal mode", func(ctx SpecContext) {
		logs, stop := runWithArgon2idUser(ctx, nil, false)
		stop()
		Expect(logs.FilterMessage(userWarning).All()).To(BeEmpty())
		Expect(logs.FilterMessageSnippet("--fips=false").All()).To(BeEmpty())
	})

	It("Should start and log a check that fails", func(ctx SpecContext) {
		logs, stop := runWithArgon2idUser(ctx, new(true), true)
		failed := logs.FilterMessage(
			"failed to check what the next release will refuse",
		).All()
		users := logs.FilterMessage(userWarning).All()
		stop()
		Expect(failed).To(HaveLen(1))
		Expect(users).To(HaveLen(1))
	})
})
