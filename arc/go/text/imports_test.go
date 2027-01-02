// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
)

var _ = Describe("MoveImports", func() {
	DescribeTable("Should give each moved import its new path",
		func(src, want string) {
			moves := map[string]string{
				"pump":      "main_pump",
				"lib.tank":  "lib.ox_tank",
				"old.valve": "new.valve",
				"authority": "levels",
			}
			edits := text.MoveImports(src, func(path string) (string, bool) {
				to, ok := moves[path]
				return to, ok
			})
			Expect(text.Rewrite(src, edits)).To(Equal(want))
		},
		Entry("a bare import, which keeps the name that the text uses",
			"import pump\npump.start()", "import main_pump as pump\npump.start()"),
		Entry("a dotted path", "import lib.tank\n", "import lib.ox_tank as tank\n"),
		Entry("a folder alone, which needs no alias",
			"import old.valve\n", "import new.valve\n"),
		Entry("an import with an alias",
			"import pump as p\np.start()", "import main_pump as p\np.start()"),
		Entry("a block",
			"import (\n    pump\n    math\n    lib.tank as t // the ox tank\n)\n",
			"import (\n    main_pump as pump\n    math\n"+
				"    lib.ox_tank as t // the ox tank\n)\n"),
		Entry("two statements", "import pump\nimport old.valve\n",
			"import main_pump as pump\nimport new.valve\n"),
		Entry("a head that is a keyword",
			"import authority\n", "import levels as authority\n"),
		Entry("a path after a rune of two bytes",
			"// µ\nimport pump\n", "// µ\nimport main_pump as pump\n"),
		Entry("text that does not parse",
			"import pump\nfunc {{ x :=", "import main_pump as pump\nfunc {{ x :="),
		Entry("the same word outside of an import",
			"import math\npump -> lib.tank", "import math\npump -> lib.tank"),
		Entry("the line after a bare import",
			"import math\npump.start()", "import math\npump.start()"),
		Entry("a longer path", "import pump.seal\n", "import pump.seal\n"),
		Entry("a path that a person still types", "import pump.\n", "import pump.\n"),
		Entry("an alias that a person still types",
			"import pump as\n", "import main_pump as\n"),
		Entry("the keyword alone", "import", "import"),
	)
})
