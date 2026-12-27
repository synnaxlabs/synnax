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
	"os"
	"os/user"
	"path/filepath"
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
	// offErr is the error of Off.
	offErr error
}

var _ launch.Gate = (*gate)(nil)

func (g *gate) Off() (bool, error) { return g.off, g.offErr }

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

// recordGate is a gate whose start is off while the folder dir has the record of a
// hold.
type recordGate struct {
	*gate
	dir string
}

func (g recordGate) Off() (bool, error) {
	held, err := installation.ReadHold(g.dir)
	return held != nil, err
}

var _ = Describe("Administrator", func() {
	It("Should return the person who used sudo, only for root", func() {
		GinkgoT().Setenv("SUDO_USER", "ana")
		want := "ana"
		if os.Geteuid() != 0 {
			want = MustSucceed(user.Current()).Username
		}
		Expect(launch.Administrator()).To(Equal(want))
	})
})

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
		Expect(launch.Hold(dir, "ana", g)).To(Succeed())
		Expect(g.off).To(BeTrue())
		held := MustSucceed(installation.ReadHold(dir))
		Expect(held.User).To(Equal("ana"))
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
		g.off = true
		Expect(launch.Hold(dir, "ana", g)).To(Succeed())
		Expect(g.off).To(BeTrue())
		Expect(installation.ReadHold(dir)).To(HaveValue(Equal(held)))
	})

	It("Should replace the record of a hold that ended", func() {
		Expect(installation.WriteHold(dir, installation.Hold{
			User:      "Operator",
			Created:   telem.TimeStamp(1),
			StartType: installation.StartTypeAutomatic,
		})).To(Succeed())
		Expect(launch.Hold(dir, "ana", g)).To(Succeed())
		held := MustSucceed(installation.ReadHold(dir))
		Expect(held.Created).To(BeNumerically(">", telem.TimeStamp(1)))
		Expect(held.StartType).To(Equal(installation.StartTypeDelayed))
	})

	It("Should change nothing when it cannot ask whether the start is off", func() {
		g.offErr = errors.New("no answer")
		Expect(launch.Hold(dir, "ana", g)).To(MatchError("no answer"))
		Expect(g.off).To(BeFalse())
		Expect(installation.ReadHold(dir)).To(BeNil())
	})

	It("Should record nothing when the start stays on", func() {
		g.err = errors.New("denied")
		Expect(launch.Hold(dir, "ana", g)).To(MatchError("denied"))
		Expect(installation.ReadHold(dir)).To(BeNil())
	})

	Describe("Held and CheckHold", func() {
		held := installation.Hold{
			User:      "Operator",
			Created:   telem.TimeStamp(1),
			StartType: installation.StartTypeAutomatic,
		}

		It("Should find no hold with no record", func() {
			g.off = true
			Expect(launch.Held(dir, g)).To(BeNil())
			Expect(launch.CheckHold(dir, g)).To(Succeed())
		})

		It("Should name the administrator and the command that ends the hold", func() {
			Expect(installation.WriteHold(dir, held)).To(Succeed())
			g.off = true
			Expect(launch.Held(dir, g)).To(HaveValue(Equal(held)))
			Expect(launch.CheckHold(dir, g)).To(MatchError(And(
				HavePrefix("Operator stopped the Core on "),
				ContainSubstring("synnax service start"),
			)))
		})

		It("Should ignore a record while the start is on", func() {
			Expect(installation.WriteHold(dir, held)).To(Succeed())
			Expect(launch.Held(dir, g)).To(BeNil())
			Expect(launch.CheckHold(dir, g)).To(Succeed())
		})

		It("Should fail when it cannot ask whether the start is off", func() {
			g.offErr = errors.New("no answer")
			Expect(launch.Held(dir, g)).Error().To(MatchError("no answer"))
			Expect(launch.CheckHold(dir, g)).To(MatchError("no answer"))
		})
	})

	Describe("CheckStart", func() {
		It("Should find nothing while the start is on", func() {
			Expect(launch.CheckStart(dir, g)).To(Succeed())
		})

		It("Should return the error of a hold", func() {
			Expect(launch.Hold(dir, "ana", g)).To(Succeed())
			Expect(launch.CheckStart(dir, g)).
				To(MatchError(HavePrefix("ana stopped the Core on ")))
		})

		It("Should say that another program disabled the service", func() {
			g.off = true
			Expect(launch.CheckStart(dir, g)).
				To(MatchError(HavePrefix("the Core service is disabled")))
		})

		It("Should fail when it cannot ask whether the start is off", func() {
			g.offErr = errors.New("no answer")
			Expect(launch.CheckStart(dir, g)).To(MatchError("no answer"))
		})

		It("Should fail when it cannot read the record of a hold", func() {
			Expect(launch.Hold(dir, "ana", g)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(dir, "hold.json"), []byte("{"), 0o600)).
				To(Succeed())
			Expect(launch.CheckStart(dir, g)).
				To(MatchError(ContainSubstring("hold.json")))
		})
	})
})
