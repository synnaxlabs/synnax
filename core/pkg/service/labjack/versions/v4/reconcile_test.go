// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4_test

import (
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v4 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v4"
	task "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
)

var _ = Describe("ReconcileReadChannels", func() {
	analog := func(port string, rng float64, negChan *uint16) v4.ReadChannel {
		return v4.ReadChannel{Variant: v4.AnalogReadChannel{
			BaseReadChannel: v4.BaseReadChannel{Key: port, Port: port},
			Range:           rng,
			NegChan:         negChan,
			Scale:           task.Scale{Variant: task.NoneScale{}},
		}}
	}
	thermocouple := func(port string, negChan *uint16) v4.ReadChannel {
		return v4.ReadChannel{Variant: v4.ThermocoupleReadChannel{
			BaseReadChannel: v4.BaseReadChannel{Key: port, Port: port},
			NegChan:         negChan,
		}}
	}

	It("Should move each negative channel to its pair and fix each bad range", func() {
		channels := []v4.ReadChannel{
			analog("AIN0", 10, new(uint16(1))),
			analog("AIN2", 10, new(uint16(127))),
			analog("AIN3", 10, new(uint16(4))),
			analog("AIN4", -1, nil),
			analog("AIN6", math.Inf(1), nil),
			thermocouple("AIN8", new(uint16(2))),
			thermocouple("AIN10", nil),
		}
		Expect(v4.ReconcileReadChannels(channels)).To(Equal([]int{1, 2, 3, 4, 5}))
		Expect(channels).To(Equal([]v4.ReadChannel{
			analog("AIN0", 10, new(uint16(1))),
			analog("AIN2", 10, new(uint16(3))),
			analog("AIN3", 10, nil),
			analog("AIN4", 10, nil),
			analog("AIN6", 10, nil),
			thermocouple("AIN8", new(uint16(9))),
			thermocouple("AIN10", nil),
		}))
	})
})
