// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framework_test

import (
	"fmt"
	"io"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/framework"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("GenerateConstants", func() {
	req := &plugin.Request{Resolutions: &resolution.Table{
		Constants: []resolution.Constant{
			{Name: "Speeds", Domains: goOutput("x/go/speed")},
			{Name: "Units", Domains: goOutput("x/go/unit")},
			{Name: "Kinds", Domains: goOutput("x/go/unit")},
			{Name: "Elsewhere"},
		},
	}}
	It("Should emit one file for each path, in order, from the constants of the path",
		func() {
			resp := MustSucceed(framework.GenerateConstants(req, "go", "k.gen.go",
				func(w io.Writer, path string, constants []resolution.Constant) error {
					_, err := fmt.Fprint(w, path, len(constants), constants[0].Name)
					return err
				},
			))
			Expect(resp.Files).To(Equal([]plugin.File{
				{
					Path:    "x/go/speed/k.gen.go",
					Content: []byte("x/go/speed1Speeds"),
				},
				{
					Path:    "x/go/unit/k.gen.go",
					Content: []byte("x/go/unit2Units"),
				},
			}))
		})

	It("Should return the error of a file that does not render", func() {
		errRender := errors.New("render")
		Expect(framework.GenerateConstants(req, "go", "k.gen.go",
			func(io.Writer, string, []resolution.Constant) error { return errRender },
		)).Error().To(MatchError(errRender))
	})
})
