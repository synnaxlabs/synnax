// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v0 "github.com/synnaxlabs/synnax/pkg/service/logix/controller/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	net "github.com/synnaxlabs/x/net/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Controller", func() {
	newController := func() v0.Controller {
		return v0.Controller{
			Key:     uuid.MustParse("22222222-2222-4222-8222-222222222222"),
			Rack:    1,
			Name:    "PLC",
			Address: net.Address{Host: "plc"},
			Path:    "1,0",
		}
	}

	It("Should have a table prefix of its own", func() {
		Expect(types.Name[v0.Controller]()).To(Equal("logix_controller"))
	})

	It("Should identify itself by its key", func() {
		c := newController()
		Expect(c.GorpKey()).To(Equal(c.Key))
		Expect(c.ResourceID()).To(Equal(resource.ID{
			Type: resource.TypeLogixController,
			Key:  c.Key.String(),
		}))
	})

	It("Should default the path to slot 0 of the backplane", func() {
		var c v0.Controller
		Expect(json.Unmarshal([]byte(`{
			"key": "22222222-2222-4222-8222-222222222222",
			"rack": 1,
			"name": "PLC",
			"address": {"host": "plc"}
		}`), &c)).To(Succeed())
		Expect(c.Path).To(Equal("1,0"))
		Expect(c.Validate()).To(Succeed())
	})

	It("Should round trip a controller through JSON", func() {
		c := newController()
		c.Reads = []v0.Read{{Key: "4", Tag: "Program:Main.Speed", Channel: 4}}
		c.Writes = []v0.Write{{Key: "7", Tag: "Valves[2].Open", Channel: 7}}
		var decoded v0.Controller
		Expect(json.Unmarshal(MustSucceed(json.Marshal(c)), &decoded)).To(Succeed())
		Expect(decoded).To(Equal(c))
	})

	DescribeTable("Should accept a path",
		func(path string) {
			c := newController()
			c.Path = path
			Expect(c.Validate()).To(Succeed())
		},
		Entry("the first slot", "1,0"),
		Entry("another slot", "1,3"),
		Entry("a bridge to another chassis", "1,1,2,192.168.1.5,1,0"),
	)

	DescribeTable(
		"Should reject an invalid controller",
		func(change func(*v0.Controller), path string) {
			c := newController()
			change(&c)
			Expect(c.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(path)),
			))
		},
		Entry("no name", func(c *v0.Controller) { c.Name = "" }, "name"),
		Entry(
			"no host",
			func(c *v0.Controller) { c.Address.Host = "" },
			"address.host",
		),
		Entry("port 0", func(c *v0.Controller) {
			c.Address.Port = new(uint16(0))
		}, "address.port"),
		Entry("no path", func(c *v0.Controller) { c.Path = "" }, "path"),
		Entry("a path of one number", func(c *v0.Controller) { c.Path = "1" }, "path"),
		Entry(
			"a path with a space",
			func(c *v0.Controller) { c.Path = "1, 0" },
			"path",
		),
		Entry("a path with a trailing comma", func(c *v0.Controller) {
			c.Path = "1,0,"
		}, "path"),
		Entry("a read with no tag", func(c *v0.Controller) {
			c.Reads = []v0.Read{{Key: "2", Channel: 2}}
		}, "reads.0.tag"),
		Entry("a read with no channel", func(c *v0.Controller) {
			c.Reads = []v0.Read{{Key: "2", Tag: "Speed"}}
		}, "reads.0.channel"),
		Entry("two reads on one channel", func(c *v0.Controller) {
			c.Reads = []v0.Read{
				{Key: "2", Tag: "Speed", Channel: 2},
				{Key: "3", Tag: "Level", Channel: 2},
			}
		}, "reads.1.channel"),
		Entry("a write with no tag", func(c *v0.Controller) {
			c.Writes = []v0.Write{{Key: "2", Channel: 2}}
		}, "writes.0.tag"),
		Entry("two writes on one channel", func(c *v0.Controller) {
			c.Writes = []v0.Write{
				{Key: "2", Tag: "Start", Channel: 2},
				{Key: "3", Tag: "Stop", Channel: 2},
			}
		}, "writes.1.channel"),
	)
})
