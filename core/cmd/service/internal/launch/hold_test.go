// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package launch_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// gate is the start of a service, in memory.
type gate struct {
	start installation.StartType
	off   bool
	// err is the error of each change.
	err error
}

var _ launch.Gate = (*gate)(nil)

func (g *gate) StartType() (installation.StartType, error) {
	if g.off {
		return installation.StartTypeManual, nil
	}
	return g.start, nil
}

func (g *gate) TurnOff() error {
	if g.err == nil {
		g.off = true
	}
	return g.err
}

func (g *gate) TurnOn(t installation.StartType) error {
	if g.err == nil {
		g.off, g.start = false, t
	}
	return g.err
}

var _ = Describe("Hold", func() {
	var (
		dir string
		g   *gate
	)
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		g = &gate{start: installation.StartTypeDelayed}
	})

	It("Should turn the start off and record who did it", func() {
		before := telem.NewTimeStamp(time.Now())
		Expect(launch.Hold(dir, g)).To(Succeed())
		Expect(g.off).To(BeTrue())
		held := MustSucceed(installation.ReadHold(dir))
		Expect(held.User).ToNot(BeEmpty())
		Expect(held.StartType).To(Equal(installation.StartTypeDelayed))
		Expect(held.Created).To(BeNumerically(">=", before))
	})

	It("Should keep the record of a hold that exists", func() {
		held := installation.Hold{
			User:      "Operator",
			Created:   telem.TimeStamp(1),
			StartType: installation.StartTypeAutomatic,
		}
		Expect(installation.WriteHold(dir, held)).To(Succeed())
		Expect(launch.Hold(dir, g)).To(Succeed())
		Expect(g.off).To(BeTrue())
		Expect(installation.ReadHold(dir)).To(HaveValue(Equal(held)))
	})

	It("Should record nothing when the start stays on", func() {
		g.err = errors.New("denied")
		Expect(launch.Hold(dir, g)).To(MatchError("denied"))
		Expect(installation.ReadHold(dir)).To(BeNil())
	})

	Describe("EndHold", func() {
		It("Should give the service its old start type back", func() {
			Expect(launch.Hold(dir, g)).To(Succeed())
			Expect(launch.EndHold(dir, g)).To(Succeed())
			Expect(*g).To(Equal(gate{start: installation.StartTypeDelayed}))
			Expect(installation.ReadHold(dir)).To(BeNil())
		})

		It("Should not change a service with no hold", func() {
			g.err = errors.New("changed")
			Expect(launch.EndHold(dir, g)).To(Succeed())
		})

		It("Should keep the hold when the start stays off", func() {
			Expect(launch.Hold(dir, g)).To(Succeed())
			g.err = errors.New("denied")
			Expect(launch.EndHold(dir, g)).To(MatchError("denied"))
			Expect(installation.ReadHold(dir)).ToNot(BeNil())
		})
	})

	Describe("CheckHold", func() {
		It("Should return no error with no hold", func() {
			Expect(launch.CheckHold(dir)).To(Succeed())
		})

		It("Should name the administrator and the command that ends the hold", func() {
			Expect(installation.WriteHold(dir, installation.Hold{
				User:      "Operator",
				Created:   telem.NewTimeStamp(time.Now()),
				StartType: installation.StartTypeAutomatic,
			})).To(Succeed())
			Expect(launch.CheckHold(dir)).To(MatchError(And(
				HavePrefix("Operator stopped the Core on "),
				ContainSubstring("synnax service start"),
			)))
		})
	})
})
