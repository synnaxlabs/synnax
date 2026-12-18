// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions_test

import (
	"fmt"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/analyzer"
	"github.com/synnaxlabs/oracle/domain/validation"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/oracle/versions"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ApplyRules", func() {
	var root string

	write := func(rel, content string) {
		GinkgoHelper()
		full := filepath.Join(root, rel)
		Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(Succeed())
		Expect(os.WriteFile(full, []byte(content), 0o644)).To(Succeed())
	}

	apply := func(live string) (*resolution.Table, *diagnostics.Files) {
		GinkgoHelper()
		write("schemas/synnax/channel.oracle", live)
		loader := analyzer.NewStandardFileLoader(root)
		r := versions.NewResolver(MustSucceed(versions.Discover(root)), loader)
		return analyzer.Analyze(
			[]string{"schemas/synnax/channel"},
			loader,
			r.ApplyRules,
		)
	}

	field := func(t resolution.Type, name string) resolution.Field {
		GinkgoHelper()
		form, ok := t.Form.(resolution.StructForm)
		Expect(ok).To(BeTrue())
		for _, f := range form.Fields {
			if f.Name == name {
				return f
			}
		}
		Fail("field not found: " + name)
		return resolution.Field{}
	}

	BeforeEach(func() {
		root = GinkgoT().TempDir()
		write("schemas/synnax/versions/channel/v0.oracle", `
Parent struct {
    rate uint32 {
        @validate min 1
    }
}

Name = string {
    @validate pattern "^[a-z]+$"
}

Channel struct extends Parent {
    name Name
    rate = 5
    port uint16 {
        @validate min 1
    }
    tag  string

    @go marshal
}
`)
	})

	It("Should give live types and fields the rules their version file states", func() {
		table, diag := apply(`Name = string

Parent struct {
    rate uint32
}

Channel struct extends Parent {
    name Name
    rate = 5
    port uint16
    tag  string {
        @validate max_length 8
    }
}
`)
		Expect(diag).To(HaveNoDiagnostics())
		name := table.MustGet("channel.Name")
		Expect(*validation.TypeRules([]resolution.Type{name}).Pattern).
			To(Equal("^[a-z]+$"))
		channel := table.MustGet("channel.Channel")
		Expect(*validation.Parse(field(channel, "port").Domains["validate"]).Min).
			To(Equal(validation.Number{Int: 1, IsInt: true}))
		By("Keeping a live rule where the version file states none")
		Expect(*validation.Parse(field(channel, "tag").Domains["validate"]).MaxLength).
			To(BeEquivalentTo(8))
		By("Giving an override its parent's version rule, as a live rule would")
		Expect(*validation.Parse(field(channel, "rate").Domains["validate"]).Min).
			To(Equal(validation.Number{Int: 1, IsInt: true}))
	})

	It("Should check a live rule against the rules of its version file", func() {
		_, diag := apply(`Name = string

Parent struct {
    rate uint32
}

Channel struct extends Parent {
    name Name {
        @go validate pattern "^[a-z]+$"
    }
    rate = 5
    port uint16
    tag  string
}
`)
		Expect(diag.Ok()).To(BeFalse())
		Expect(diag.String()).To(ContainSubstring(
			"channel.Channel.name has both a @validate and a @go validate pattern rule",
		))
	})

	It("Should expand a live pattern reference to a version file pattern", func() {
		table, diag := apply(`Name = string

Parent struct {
    rate uint32
}

Channel struct extends Parent {
    name Name
    rate = 5
    port uint16
    tag  string {
        @validate pattern "^{Name}-[0-9]$"
    }
}
`)
		Expect(diag).To(HaveNoDiagnostics())
		tag := field(table.MustGet("channel.Channel"), "tag")
		Expect(*validation.Parse(tag.Domains["validate"]).Pattern).
			To(Equal("^(?:[a-z]+)-[0-9]$"))
	})

	It("Should reject a live rule where the version file states rules", func() {
		_, diag := apply(`Name = string {
    @validate max_length 4
}

Parent struct {
    rate uint32
}

Channel struct extends Parent {
    name Name
    rate = 5
    port uint16
    tag  string
}
`)
		Expect(diag.Ok()).To(BeFalse())
		Expect(diag.String()).To(ContainSubstring(
			"Name states @validate, but " +
				"schemas/synnax/versions/channel/v0.oracle states its rules",
		))
	})

	writeV1 := func() {
		GinkgoHelper()
		write("schemas/synnax/versions/channel/v1.oracle", `
Name = v0.Name

Parent = v0.Parent

Channel struct extends v0.Channel {
    port {
        @doc value "is the port."
    }
}

Scale union on type {
    linear {
        slope float64 {
            @validate min 1
        }
    }

    @go marshal
}
`)
	}

	liveV1 := `Name = string

Parent struct {
    rate uint32
}

Channel struct extends Parent {
    name Name
    rate = 5
    port uint16 {
        @doc value "is the port."
    }
    tag  string
}

Scale union on type {
    linear {
        slope float64%s
    }
}
`

	It("Should apply rules that a patch carries and inline variants state", func() {
		writeV1()
		table, diag := apply(`Name = string

Parent struct {
    rate uint32
}

Channel struct extends Parent {
    name Name
    rate = 5
    port uint16 {
        @doc value "is the port."
    }
    tag  string
}

Scale union on type {
    linear {
        slope float64
    }
}
`)
		Expect(diag).To(HaveNoDiagnostics())
		port := field(table.MustGet("channel.Channel"), "port")
		Expect(*validation.Parse(port.Domains["validate"]).Min).
			To(Equal(validation.Number{Int: 1, IsInt: true}))
		scale, ok := table.MustGet("channel.Scale").Form.(resolution.UnionForm)
		Expect(ok).To(BeTrue())
		payload := MustBeOk(scale.Variants[0].Type.Resolve(table))
		Expect(*validation.Parse(field(payload, "slope").Domains["validate"]).Min).
			To(Equal(validation.Number{Int: 1, IsInt: true}))
	})

	It("Should apply a variant field rule that a union patch carries", func() {
		writeV1()
		write("schemas/synnax/versions/channel/v2.oracle", `
Name = v0.Name

Parent = v0.Parent

Channel = v1.Channel

Scale union on type extends v1.Scale {
    linear {
        slope {
            @doc value "is the slope."
        }
    }
}
`)
		table, diag := apply(fmt.Sprintf(liveV1, ` {
            @doc value "is the slope."
        }`))
		Expect(diag).To(HaveNoDiagnostics())
		scale, ok := table.MustGet("channel.Scale").Form.(resolution.UnionForm)
		Expect(ok).To(BeTrue())
		payload := MustBeOk(scale.Variants[0].Type.Resolve(table))
		Expect(*validation.Parse(field(payload, "slope").Domains["validate"]).Min).
			To(Equal(validation.Number{Int: 1, IsInt: true}))
	})

	It("Should reject a live rule on an inline variant field", func() {
		writeV1()
		_, diag := apply(fmt.Sprintf(liveV1, ` {
            @validate min 2
        }`))
		Expect(diag.Ok()).To(BeFalse())
		Expect(diag.String()).To(ContainSubstring(
			"Scale.linear.slope states @validate, but " +
				"schemas/synnax/versions/channel/v1.oracle states its rules",
		))
	})
})
