// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	framertestutil "github.com/synnaxlabs/synnax/pkg/service/framer/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestCalculated(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Framer Calculation Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var testSubject = control.Subject{Name: "test_writer"}

// serviceConfig returns the config of a calculation service that reads from svcs on
// node, with a new writer and iterator service.
func serviceConfig(
	node testutil.Node,
	svcs framertestutil.Services,
) calculation.ServiceConfig {
	GinkgoHelper()
	return calculation.ServiceConfig{
		DB:     node.DB,
		Framer: node.Framer,
		Writer: MustSucceed(writer.NewService(writer.ServiceConfig{
			DB:      node.DB,
			Framer:  node.Framer,
			Channel: svcs.Channel,
		})),
		Iterator: MustSucceed(iterator.NewService(iterator.ServiceConfig{
			DB:          node.DB,
			Framer:      node.Framer,
			Channel:     svcs.Channel,
			Calculation: svcs.Calculation,
		})),
		Channel:      svcs.Channel,
		Calculation:  svcs.Calculation,
		ChannelGraph: svcs.ChannelGraph,
	}
}
