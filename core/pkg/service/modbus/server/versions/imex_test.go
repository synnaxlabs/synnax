// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ = Describe("DecodeImExEnvelope", func() {
	ItDecodes(
		resource.TypeModbusServer,
		versions.Latest,
		versions.DecodeImExEnvelope,
		`"request_policy":{"max_read_registers":125}`,
		HaveField("RequestPolicy.MaxReadRegisters", uint16(125)),
	)
})
