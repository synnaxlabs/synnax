// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "github.com/synnaxlabs/arc/graph/versions/v1"
	xmsgpack "github.com/synnaxlabs/x/encoding/msgpack"
	msgpacktestutil "github.com/synnaxlabs/x/encoding/msgpack/testutil"
	xjson "github.com/synnaxlabs/x/json"
	"github.com/synnaxlabs/x/spatial"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Graph", func() {
	Describe("DecodeMsgpack", func() {
		It(
			"Should lift legacy inline node type and config into the inputs map",
			func() {
				legacy := struct {
					Nodes []struct {
						Key      string       `msgpack:"key"`
						Type     string       `msgpack:"type"`
						Config   xjson.Object `msgpack:"config"`
						Position spatial.XY   `msgpack:"position"`
					} `msgpack:"nodes"`
				}{
					Nodes: []struct {
						Key      string       `msgpack:"key"`
						Type     string       `msgpack:"type"`
						Config   xjson.Object `msgpack:"config"`
						Position spatial.XY   `msgpack:"position"`
					}{
						{
							Key:    "n1",
							Type:   "on",
							Config: xjson.Object{"channel": int8(12)},
						},
						{Key: "n2", Type: "printer"},
					},
				}
				data := MustSucceed(msgpacktestutil.Marshal(legacy))
				var decoded v1.Graph
				Expect(xmsgpack.Unmarshal(data, &decoded)).To(Succeed())
				Expect(decoded.Nodes).To(HaveLen(2))
				Expect(decoded.Inputs["n1"]).To(SatisfyAll(
					HaveKeyWithValue("type", "on"),
					HaveKeyWithValue("channel", int8(12)),
				))
				Expect(decoded.Inputs["n2"]).To(HaveKeyWithValue("type", "printer"))
			},
		)
	})
})
