// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package password_test

import (
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"unicode/utf8"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/text/secure/precis"
)

const (
	schemaPath  = "../../../../../schemas/synnax/password.oracle"
	fixturePath = "../../../../testdata/username/names.json"
	// virama is a Devanagari consonant and virama, after which RFC 5892 allows a
	// zero-width joiner or non-joiner.
	virama = "\u0915\u094D"
)

// clientPatterns returns the @ts and @py username patterns of the password schema.
func clientPatterns() []string {
	GinkgoHelper()
	schema := MustSucceed(os.ReadFile(schemaPath))
	rule := regexp.MustCompile(`@(?:ts|py) validate\s+pattern\s+("(?:[^"\\]|\\.)*")`)
	matches := rule.FindAllSubmatch(schema, -1)
	Expect(matches).To(HaveLen(2))
	patterns := make([]string, 0, len(matches))
	for _, m := range matches {
		patterns = append(patterns, MustSucceed(strconv.Unquote(string(m[1]))))
	}
	return patterns
}

// coreAccepts reports whether the Core's username profile accepts name.
func coreAccepts(name string) bool {
	_, err := precis.UsernameCasePreserved.String(name)
	return err == nil
}

var _ = Describe("Client username pattern", func() {
	var pattern *regexp.Regexp

	BeforeEach(func() {
		patterns := clientPatterns()
		Expect(patterns[0]).To(Equal(patterns[1]))
		pattern = regexp.MustCompile(patterns[0])
	})

	It("Should accept each code point that the Core accepts", func() {
		var refused []rune
		for r := rune(0); r <= utf8.MaxRune; r++ {
			if !utf8.ValidRune(r) {
				continue
			}
			for _, name := range []string{string(r), virama + string(r)} {
				if coreAccepts(name) && !pattern.MatchString(name) {
					refused = append(refused, r)
				}
			}
		}
		Expect(refused).To(BeEmpty())
	})

	It("Should agree with the Core on the shared fixture", func() {
		var names struct {
			Accepted []string `json:"accepted"`
			Refused  []string `json:"refused"`
		}
		Expect(json.Unmarshal(MustSucceed(os.ReadFile(fixturePath)), &names)).
			To(Succeed())
		for _, name := range names.Accepted {
			Expect(coreAccepts(name)).To(BeTrue(), name)
			Expect(pattern.MatchString(name)).To(BeTrue(), name)
		}
		for _, name := range names.Refused {
			Expect(coreAccepts(name)).To(BeFalse(), name)
			Expect(pattern.MatchString(name)).To(BeFalse(), name)
		}
	})
})
