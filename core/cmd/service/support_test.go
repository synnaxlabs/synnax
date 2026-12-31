// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Support file", func() {
	// A flag that is new needs a decision: add it here when it holds a secret, and to
	// the public keys of the installation package when it does not.
	It("Should show the value of each setting but the secrets", func() {
		secrets := set.New(
			start.FlagPassword,
			start.FlagLicenseKey,
			start.FlagSecretsKey,
		)
		cmd := &cobra.Command{}
		start.AddFlags(cmd)
		cmd.Flags().VisitAll(func(flag *pflag.Flag) {
			path := filepath.Join(GinkgoT().TempDir(), "config.yaml")
			Expect(os.WriteFile(path, []byte(flag.Name+": some-value\n"), 0o600)).
				To(Succeed())
			files := MustSucceed(
				installation.SupportFile(installation.SupportFileConfig{
					ConfigPath: path,
					ReadLog:    func(int) ([]byte, error) { return nil, nil },
				}),
			)
			want := "some-value"
			if secrets.Contains(flag.Name) {
				want = "<removed>"
			}
			Expect(
				string(files["config.yaml"]),
			).To(Equal(flag.Name + ": " + want + "\n"))
		})
	})
})
