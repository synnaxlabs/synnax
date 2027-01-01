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
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/sift/versions"
	v0 "github.com/synnaxlabs/synnax/pkg/service/sift/versions/v0"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("StreamConfigLadder", func() {
	It("Should give a v0 body the typed key of its device", func(ctx SpecContext) {
		cfg := MustSucceed(versions.StreamConfigLadder.Decode(
			ctx,
			v0.Version,
			msgpack.EncodedJSON{
				"device":   "staging-sift",
				"asset":    "rig",
				"channels": []any{},
				"labels":   []any{},
			},
		))
		Expect(cfg.Device).To(HaveValue(Equal(device.TypedKey("staging-sift"))))
		Expect(cfg.Asset).To(Equal("rig"))
	})
})
