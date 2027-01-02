// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package layer opens service layers for tests.
package layer

import (
	"context"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// Open opens a service layer on node with an insecure security provider and a license
// that covers it. Fields set on cfgs take precedence.
func Open(
	ctx context.Context,
	node disttestutil.Node,
	cfgs ...service.LayerConfig,
) (*service.Layer, error) {
	sec, err := security.NewProvider(security.ProviderConfig{
		Insecure: new(true),
	})
	if err != nil {
		return nil, err
	}
	signer := svctestutil.NewSigner()
	base := service.LayerConfig{
		Distribution: node.Layer,
		Security:     sec,
		Storage:      node.Storage,
		License: license.ServiceConfig{
			Key:     signer.Sign(svctestutil.NewLicense()),
			Anchors: signer.Anchors,
			// The hashes of the real addresses are slow to make on purpose.
			Fingerprint: license.Fingerprint{"a1", "2:b2"},
		},
		// A fixed key lets a test reopen a layer on the same node.
		SecretsKey:         secret.EncryptionKey{1},
		WeakPasswordHashes: new(true),
		ArcSyncDelay:       5 * telem.Millisecond,
	}
	return service.OpenLayer(ctx, append([]service.LayerConfig{base}, cfgs...)...)
}

// Start opens a layer as Open does, runs it and its Driver, and returns once the Driver
// has configured the stored tasks of its rack. The goroutines of those tasks are then
// in the baseline of a later leak check. The layer logs to an observer, so an
// Instrumentation set on cfgs has no effect.
func Start(
	ctx context.Context,
	node disttestutil.Node,
	cfgs ...service.LayerConfig,
) *service.Layer {
	ginkgo.GinkgoHelper()
	core, logs := observer.New(zap.InfoLevel)
	logger := testutil.MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
		ZapLogger: zap.New(core),
	}))
	l := testutil.MustSucceed(Open(ctx, node, append(cfgs, service.LayerConfig{
		Instrumentation: alamos.New("layer", alamos.WithLogger(logger)),
	})...))
	var (
		lifetimes = lifetime.NewStack()
		started   = make(chan struct{})
	)
	testutil.StartRun(func(ctx context.Context) error {
		l.Start(ctx, lifetimes)
		close(started)
		<-ctx.Done()
		return nil
	})
	gomega.Eventually(started).Should(gomega.BeClosed())
	// This cleanup runs before the one of StartRun, so the lifetimes stop in order
	// while their ctx is live.
	ginkgo.DeferCleanup(func(ctx ginkgo.SpecContext) {
		gomega.Expect(lifetimes.Stop(ctx)).To(gomega.Succeed())
	})
	gomega.Eventually(l.Signals.Ready()).Should(gomega.BeClosed())
	gomega.Eventually(func() int {
		return logs.FilterMessage("configured existing tasks").Len()
	}).WithTimeout(configureTimeout).Should(gomega.Equal(1))
	return l
}

const configureTimeout = 10 * time.Second
