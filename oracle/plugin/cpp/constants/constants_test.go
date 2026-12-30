// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package constants_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/cpp/constants"
	. "github.com/synnaxlabs/oracle/testutil"
)

const file = "constants.gen.h"

var _ = Describe("C++ Constants Plugin", func() {
	var (
		loader *MockFileLoader
		p      *constants.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = constants.New(constants.DefaultOptions())
	})

	It("Should have the name, domains, and requirements of a C++ plugin", func() {
		Expect(p.Name()).To(Equal("cpp/constants"))
		Expect(p.Domains()).To(Equal([]string{"cpp"}))
		Expect(p.Requires()).To(Equal([]string{"cpp/types"}))
	})

	It("Should emit no files when no schema declares a constant", func() {
		resp := MustGenerate(`
			@cpp output "x/cpp/unit"

			Unit struct {
				symbol string
			}
		`, "unit", loader, p)
		Expect(resp.Files).To(BeEmpty())
	})

	It("Should return one list of structs from a function", func() {
		resp := MustGenerate(`
			@cpp output "x/cpp/unit"

			Kind enum {
				pressure    = "pressure"
				temperature = "temperature"
			}

			Unit struct {
				symbol  string
				kind    Kind
				factor  float64
				offset  float64  = 0.0
				aliases string[] = []
			}

			Units const Unit[] = [
				{
					symbol = "psi",
					kind = pressure,
					factor = 6894.757293168362,
					aliases = ["lbf/in²", "lb/in²"]
				},
				{ symbol = "°C", kind = temperature, factor = 1.0, offset = 273.15 }
			] {
				@doc value "holds each unit."
			}
		`, "unit", loader, p)
		Expect(resp.Files).To(HaveLen(1))
		Expect(resp.Files[0].Path).To(Equal("x/cpp/unit/" + file))
		ExpectContent(resp, file).ToContain(
			"#include <vector>\n\n#include \"x/cpp/unit/types.gen.h\"\n\n"+
				"namespace x::unit {\n/// @brief units holds each unit.\n"+
				"inline const std::vector<Unit> &units() {\n"+
				"    static const std::vector<Unit> VALUES = {\n",
			`        {.symbol = "psi", .kind = KIND_PRESSURE, `+
				`.factor = 6894.757293168362, .offset = 0.000000, `+
				`.aliases = {"lbf/in²", "lb/in²"}},`,
			`        {.symbol = "°C", .kind = KIND_TEMPERATURE, .factor = 1.000000, `+
				`.offset = 273.150000, .aliases = {}},`,
			"\n    };\n    return VALUES;\n}\n",
		)
	})

	It("Should write the values of a list that has no struct", func() {
		resp := MustGenerate(`
			@cpp output "x/cpp/words"

			Kind enum {
				mass = "mass"
			}

			Names const string[] = ["a", "b"]
			Counts const uint8[] = [1, 2]
			Flags const bool[] = [true, false]
			Kinds const Kind[] = [mass]
			Code uint32
			UsedCodes const Code[] = [7]
			Empty const string[] = []
		`, "words", loader, p)
		ExpectContent(resp, file).ToContain(
			"#include <vector>\n#include <string>\n#include <cstdint>\n",
			"const std::vector<std::string> &names() {",
			"VALUES = {\n        \"a\",\n        \"b\",\n    };",
			"const std::vector<std::uint8_t> &counts() {",
			"const std::vector<bool> &flags() {",
			"const std::vector<std::string> &kinds() {",
			"VALUES = {\n        KIND_MASS,\n    };",
			"const std::vector<Code> &used_codes() {",
			"VALUES = {\n        Code(7),\n    };",
			"const std::vector<std::string> &empty() {",
			"VALUES = {\n    };",
		)
	})

	It("Should include no types for a list of a built-in type", func() {
		resp := MustGenerate(`
			@cpp output "x/cpp/words"

			Names const string[] = ["a"]
		`, "words", loader, p)
		ExpectContent(resp, file).ToNotContain("types.gen.h")
	})

	It("Should skip a constant that C++ omits", func() {
		resp := MustGenerate(`
			@cpp output "x/cpp/words"

			Kind enum {
				mass = "mass"
			}

			Names const string[] = ["a"] {
				@cpp omit
			}
		`, "words", loader, p)
		Expect(resp.Files).To(BeEmpty())
	})
})
