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
	"text/template"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/framework"
	"github.com/synnaxlabs/oracle/resolution"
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
	names := func(path string, constants []resolution.Constant) any {
		out := []string{path}
		for _, k := range constants {
			out = append(out, k.Name)
		}
		return out
	}

	It("Should emit one file for each path, in order, from the constants of the path",
		func() {
			tmpl := template.Must(template.New("names").Parse("{{.}}"))
			resp := MustSucceed(
				framework.GenerateConstants(req, "go", "k.gen.go", tmpl, names),
			)
			Expect(resp.Files).To(Equal([]plugin.File{
				{
					Path:    "x/go/speed/k.gen.go",
					Content: []byte("[x/go/speed Speeds]"),
				},
				{
					Path:    "x/go/unit/k.gen.go",
					Content: []byte("[x/go/unit Units Kinds]"),
				},
			}))
		})

	It("Should return the error of the template", func() {
		tmpl := template.Must(template.New("bad").Parse("{{.Missing}}"))
		Expect(framework.GenerateConstants(req, "go", "k.gen.go", tmpl, names)).
			Error().To(MatchError(ContainSubstring("Missing")))
	})
})
