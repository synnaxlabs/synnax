// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package firewall_test

import (
	"context"
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/cmd/service/internal/firewall"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

// rule is a rule as Windows stores it.
type rule struct {
	Name, Program, Protocol, Remote, Profile, Direction, Action, Enabled string
}

// readRules returns each rule of the computer with a name that starts with prefix.
func readRules(ctx context.Context, prefix string) []rule {
	GinkgoHelper()
	out := MustSucceed(exec.CommandContext(
		ctx,
		"powershell.exe",
		"-NoProfile",
		"-NonInteractive",
		"-Command",
		"$ErrorActionPreference='Stop'; [Console]::OutputEncoding=[Text.Encoding]::UTF8;"+
			"$r=@((New-Object -ComObject HNetCfg.FwPolicy2).Rules | "+
			"Where-Object { $_.Name.StartsWith('"+prefix+"') } | ForEach-Object { "+
			"@{ Name=$_.Name; Program=$_.ApplicationName; Protocol=\"$($_.Protocol)\"; "+
			"Remote=$_.RemoteAddresses; Profile=\"$($_.Profiles)\"; "+
			"Direction=\"$($_.Direction)\"; Action=\"$($_.Action)\"; "+
			"Enabled=\"$($_.Enabled)\" } }); ConvertTo-Json -Compress -InputObject $r",
	).Output())
	var rules []rule
	Expect(json.Unmarshal(out, &rules)).To(Succeed())
	return rules
}

var _ = Describe("Rules", func() {
	var rules firewall.Rules
	BeforeEach(func() {
		if !windows.GetCurrentProcessToken().IsElevated() {
			Skip("Only an administrator can change the firewall")
		}
		rules = firewall.Rules{
			Name:    "Synnax spec " + uuid.NewString(),
			Program: filepath.Join(GinkgoT().TempDir(), "b\u00fcro", "synnax.exe"),
		}
		DeferCleanup(func(ctx SpecContext) {
			Expect(rules.Close(ctx)).To(Succeed())
			Expect(readRules(ctx, rules.Name)).To(BeEmpty())
		})
	})
	// expected is the rules that Set adds. Windows calls TCP 6, incoming 1, and the
	// profiles domain 1, private 2, and public 4.
	expected := func() []any {
		add := func(name, remote, profile string) rule {
			return rule{
				Name:      rules.Name + name,
				Program:   rules.Program,
				Protocol:  "6",
				Remote:    remote,
				Profile:   profile,
				Direction: "1",
				Action:    "1",
				Enabled:   "True",
			}
		}
		return []any{
			add(" (private and domain networks)", "*", "3"),
			add(" (public networks, same subnet)", "LocalSubnet", "4"),
		}
	}

	It("Should let in each computer that the network allows, and no more", func(
		ctx SpecContext,
	) {
		MustSucceed(rules.Set(ctx, true))
		Expect(readRules(ctx, rules.Name)).To(ConsistOf(expected()...))
	})

	It("Should replace the rules of an older program", func(ctx SpecContext) {
		old := rules
		old.Program += ".old"
		MustSucceed(old.Set(ctx, true))
		undo := MustSucceed(rules.Set(ctx, true))
		Expect(readRules(ctx, rules.Name)).To(ConsistOf(expected()...))
		Expect(undo()).To(Succeed())
		Expect(readRules(ctx, rules.Name)).To(ConsistOf(expected()...))
	})

	It("Should remove the rules on an undo when there was none", func(ctx SpecContext) {
		undo := MustSucceed(rules.Set(ctx, true))
		Expect(undo()).To(Succeed())
		Expect(readRules(ctx, rules.Name)).To(BeEmpty())
	})

	It("Should put the rules back on an undo after it removed them", func(
		ctx SpecContext,
	) {
		MustSucceed(rules.Set(ctx, true))
		undo := MustSucceed(rules.Set(ctx, false))
		Expect(readRules(ctx, rules.Name)).To(BeEmpty())
		Expect(undo()).To(Succeed())
		Expect(readRules(ctx, rules.Name)).To(ConsistOf(expected()...))
	})

	It("Should keep a rule that a person made", func(ctx SpecContext) {
		person := rules.Name + " by hand"
		netsh := func(ctx context.Context, args ...string) error {
			out, err := exec.CommandContext(
				ctx,
				"netsh.exe",
				append([]string{"advfirewall", "firewall"}, args...)...,
			).CombinedOutput()
			return errors.Wrap(err, string(out))
		}
		Expect(netsh(
			ctx,
			"add", "rule", "name="+person, "dir=in", "action=allow",
			"program="+rules.Program,
		)).To(Succeed())
		// The context of the spec ends before the cleanup, which has its own.
		DeferCleanup(func(ctx SpecContext) {
			Expect(netsh(ctx, "delete", "rule", "name="+person)).To(Succeed())
		})
		MustSucceed(rules.Set(ctx, true))
		Expect(rules.Close(ctx)).To(Succeed())
		Expect(readRules(ctx, rules.Name)).
			To(ConsistOf(HaveField("Name", Equal(person))))
	})

	It("Should add no rule for a program that Windows refuses", func(ctx SpecContext) {
		rules.Program = `C:\bad|name\synnax.exe`
		Expect(rules.Set(ctx, true)).Error().
			To(MatchError(ContainSubstring("Windows Firewall: ")))
		Expect(readRules(ctx, rules.Name)).To(BeEmpty())
	})

	It("Should name the rules as the management tool reads them", func(
		ctx SpecContext,
	) {
		var contract struct {
			Windows struct {
				FirewallRules []string `json:"firewall_rules"`
			} `json:"windows"`
		}
		Expect(json.Unmarshal(
			MustSucceed(os.ReadFile("../../../../testdata/manager/requests.json")),
			&contract,
		)).To(Succeed())
		MustSucceed(rules.Set(ctx, true))
		names := lo.Map(readRules(ctx, rules.Name), func(r rule, _ int) string {
			return strings.Replace(r.Name, rules.Name, "Synnax Core", 1)
		})
		Expect(names).To(ConsistOf(contract.Windows.FirewallRules))
	})

	It("Should do nothing when there is no rule to remove", func(ctx SpecContext) {
		Expect(rules.Close(ctx)).To(Succeed())
	})
})
