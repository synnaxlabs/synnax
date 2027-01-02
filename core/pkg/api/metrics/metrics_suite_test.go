// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package metrics_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/api/metrics"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/metrics/load"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPIMetrics(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "API Metrics Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db    *gorp.DB
	svc   *service.Layer
	grant apitestutil.GrantFunc
	// retrieveLoad runs the RetrieveLoad route as the API layer binds it.
	retrieveLoad freighter.UnaryHandler[metrics.RetrieveLoadRequest, load.Load]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	store := DeferClose(storagetestutil.OpenLayer(
		GinkgoT().Context(),
		storagetestutil.OnDisk(10*telem.Gigabyte, 4*telem.Gigabyte),
	))
	node := testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
	db = node.DB
	svc = MustOpenContext(layer.Open(ctx, node))
	grant = apitestutil.NewGrant(db, svc)
	apiSvc := MustSucceed(metrics.NewService(metrics.ServiceConfig{
		Metrics: svc.Metrics,
	}))
	retrieveLoad = bind.Read(apitestutil.NewBinder(db, svc), apiSvc.RetrieveLoad)
})
