// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package common_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/common"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/oracle/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("GenerateActions", func() {
	var loader *MockFileLoader
	BeforeEach(func() { loader = NewMockFileLoader() })

	never := func(resolution.Type, string) bool { return false }
	generateName := func(
		typ resolution.Type,
		actions []resolution.Action,
		outputPath string,
		_ *plugin.Request,
	) ([]byte, error) {
		var b strings.Builder
		b.WriteString(typ.QualifiedName + "@" + outputPath + ":")
		for _, a := range actions {
			b.WriteString(a.Name)
		}
		return []byte(b.String()), nil
	}

	It("Should emit one file per type with actions at its output path", func() {
		req := MustGenerateRequest(`
			@go output "core/pkg/service/counter"

			Counter struct {
				key uuid

				action Reset {}
			}
		`, "counter", loader)
		resp := MustSucceed(common.GenerateActions(
			req, "go", "actions.gen.go", never, generateName,
		))
		Expect(resp.Files).To(HaveLen(1))
		Expect(resp.Files[0].Path).To(Equal("core/pkg/service/counter/actions.gen.go"))
		Expect(string(resp.Files[0].Content)).To(Equal(
			"counter.Counter@core/pkg/service/counter:Reset",
		))
	})

	It("Should skip types without actions", func() {
		req := MustGenerateRequest(`
			@go output "core/pkg/service/user"

			User struct {
				key uuid
			}
		`, "user", loader)
		resp := MustSucceed(common.GenerateActions(
			req, "go", "actions.gen.go", never, generateName,
		))
		Expect(resp.Files).To(BeEmpty())
	})

	It("Should skip types that skip returns true for", func() {
		req := MustGenerateRequest(`
			@go output "core/pkg/service/counter"

			Counter struct {
				key uuid

				action Reset {}
			}
		`, "counter", loader)
		var langs []string
		skip := func(_ resolution.Type, lang string) bool {
			langs = append(langs, lang)
			return true
		}
		resp := MustSucceed(common.GenerateActions(
			req, "go", "actions.gen.go", skip, generateName,
		))
		Expect(resp.Files).To(BeEmpty())
		Expect(langs).To(Equal([]string{"go"}))
	})

	It("Should skip types with no output path for the language", func() {
		req := MustGenerateRequest(`
			@go output "core/pkg/service/counter"

			Counter struct {
				key uuid

				action Reset {}
			}
		`, "counter", loader)
		resp := MustSucceed(common.GenerateActions(
			req, "py", "actions.gen.py", never, generateName,
		))
		Expect(resp.Files).To(BeEmpty())
	})

	It("Should return an error when two types with actions share an output", func() {
		req := MustGenerateRequest(`
			@go output "core/pkg/service/counter"

			Counter struct {
				key uuid

				action Reset {}
			}

			Gauge struct {
				key uuid

				action Clear {}
			}
		`, "counter", loader)
		Expect(common.GenerateActions(
			req, "go", "actions.gen.go", never, generateName,
		)).Error().To(MatchError(
			"core/pkg/service/counter: only one type with actions is allowed per " +
				"output, found counter.Counter and counter.Gauge",
		))
	})

	It("Should return the error of generate", func() {
		req := MustGenerateRequest(`
			@go output "core/pkg/service/counter"

			Counter struct {
				key uuid

				action Reset {}
			}
		`, "counter", loader)
		generateErr := errors.New("generate failed")
		Expect(common.GenerateActions(
			req,
			"go",
			"actions.gen.go",
			never,
			func(
				resolution.Type,
				[]resolution.Action,
				string,
				*plugin.Request,
			) ([]byte, error) {
				return nil, generateErr
			},
		)).Error().To(MatchError(generateErr))
	})
})
