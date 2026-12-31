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
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/analyzer"
	"github.com/synnaxlabs/oracle/versions"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("MergeLive", func() {
	var (
		root  string
		write func(rel, content string)
	)

	BeforeEach(func() {
		root = GinkgoT().TempDir()
		write = func(rel, content string) {
			GinkgoHelper()
			full := filepath.Join(root, rel)
			Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(Succeed())
			Expect(os.WriteFile(full, []byte(content), 0o644)).To(Succeed())
		}
		write("licenses/headers/template.txt", `Copyright {{YEAR}} Synnax Labs, Inc.

Use of this software is governed by the Business Source License included in the file
licenses/BSL.txt.
`)
	})

	resolver := func() (*versions.Resolver, versions.Chain) {
		GinkgoHelper()
		chains := MustSucceed(versions.Discover(root))
		r := versions.NewResolver(chains, analyzer.NewStandardFileLoader(root))
		chain, ok := chains["schemas/synnax/channel"]
		Expect(ok).To(BeTrue())
		return r, chain
	}

	It("Should project version-owned content and carry live annotations", func(
		ctx SpecContext,
	) {
		write("schemas/synnax/versions/channel/v0.oracle", `
Key = uuid

Channel struct {
    key  Key    {
        @doc value "identifies the channel."
        @key
    }
    name string {
        @doc value "names the channel."
    }

    @doc value "is a channel."
    @go marshal
}
`)
		liveSource := `import "schemas/x/telem"

@ts output "client/ts/src/channel"
@pb

Key = uuid {
    @go hand
    @ts to_number
}

Channel struct {
    key  Key    {
        @doc value "identifies the channel."
        @key
        @index lookup
    }
    name string {
        @doc value "names the channel."
        @validate required
    }

    @doc value "is a channel."
    @go output "core/pkg/service/channel"
    @retrieve
}

New struct {
    name string
}
`
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, liveSource))
		Expect(merged).To(ContainSubstring("Copyright"))
		Expect(merged).To(ContainSubstring(`@ts output "client/ts/src/channel"`))
		Expect(merged).To(ContainSubstring("@pb"))
		// Version-owned marshal projected from the version file.
		Expect(merged).To(ContainSubstring("@go marshal"))
		// Live-owned annotations carried through the merge.
		Expect(merged).To(ContainSubstring("@index lookup"))
		Expect(merged).To(ContainSubstring("@validate required"))
		Expect(merged).To(MatchRegexp(`@go output +"core/pkg/service/channel"`))
		Expect(merged).To(ContainSubstring("@retrieve"))
		Expect(merged).To(ContainSubstring("@ts to_number"))
		// Wire-only declaration preserved verbatim.
		Expect(merged).To(ContainSubstring("New struct"))
		// The merge is idempotent: merging its own output changes nothing.
		Expect(versions.MergeLive(ctx, r, chain, merged)).To(Equal(merged))
	})

	It(
		"Should carry live-only annotations on union variant fields, scoped per variant",
		func(ctx SpecContext) {
			write("schemas/synnax/versions/channel/v0.oracle", `
Scale union on type {
    linear {
        slope float64 = 1
    }
    map {
        scaled_min float64 = 0
        scaled_max float64 = 1
        slope      float64 = 1
    }

    @go marshal
}

Channel struct {
    scale Scale = linear

    @go marshal
}
`)
			liveSource := `@go output "core/pkg/service/channel"

Scale union on type {
    linear {
        slope float64 = 1 {
            @validate required
        }
    }
    map {
        scaled_min float64 = 0 {
            @default group "scaled"
        }
        scaled_max float64 = 1 {
            @default group "scaled"
        }
        slope      float64 = 1
    }
}

Channel struct {
    scale Scale = linear
}
`
			r, chain := resolver()
			merged := MustSucceed(versions.MergeLive(ctx, r, chain, liveSource))
			Expect(merged).To(ContainSubstring(`@default group "scaled"`))
			Expect(strings.Count(merged, `@default group "scaled"`)).To(Equal(2))
			// linear.slope carries the marker; map.slope, sharing the name, does not.
			Expect(strings.Count(merged, "@validate required")).To(Equal(1))
			Expect(versions.MergeLive(ctx, r, chain, merged)).To(Equal(merged))
		},
	)

	It("Should carry live-only annotations on union variants", func(ctx SpecContext) {
		write("schemas/synnax/versions/channel/v0.oracle", `
Scale union on type {
    linear {
        slope float64
    }
    none {}

    @go marshal
}
`)
		liveSource := `@go output "core/pkg/service/channel"
@pb

Scale union on type {
    linear {
        slope float64 {
            @pb number 2
        }

        @pb reserved 1
    }
    none {}
}
`
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, liveSource))
		Expect(merged).To(ContainSubstring("@pb reserved 1"))
		Expect(strings.Count(merged, "@pb reserved 1")).To(Equal(1))
		Expect(versions.MergeLive(ctx, r, chain, merged)).To(Equal(merged))
	})

	It("Should drop a variant that a patch omits, with its live annotations", func(
		ctx SpecContext,
	) {
		write("schemas/synnax/versions/channel/v0.oracle", `
Scale union on type {
    linear {
        slope float64
    }
    none {}

    @go marshal
}
`)
		write("schemas/synnax/versions/channel/v1.oracle", `
Scale union on type extends v0.Scale {
    -none
}
`)
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, `Scale union on type {
    linear {
        slope float64
    }
    none {
        @doc value "is a removed variant."
    }
}
`))
		Expect(merged).To(ContainSubstring("linear"))
		Expect(merged).ToNot(ContainSubstring("none"))
		Expect(versions.MergeLive(ctx, r, chain, merged)).To(Equal(merged))
	})

	It("Should carry live-owned action declarations through the merge", func(
		ctx SpecContext,
	) {
		write("schemas/synnax/versions/channel/v0.oracle", `
Channel struct {
    name string {
        @doc value "names the channel."
    }

    @go marshal
}
`)
		liveSource := `Channel struct {
    name string {
        @doc value "names the channel."
    }

    action Rename {
        name string {
            @doc value "is the new name."
        }

        @doc value "renames the channel."
    }

    @go marshal
}
`
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, liveSource))
		Expect(merged).To(ContainSubstring("action Rename {"))
		Expect(merged).To(ContainSubstring("is the new name."))
		Expect(merged).To(ContainSubstring("renames the channel."))
		Expect(versions.MergeLive(ctx, r, chain, merged)).To(Equal(merged))
	})

	It("Should carry the live-owned actions of a union through the merge", func(
		ctx SpecContext,
	) {
		write("schemas/synnax/versions/channel/v0.oracle", `
Channel union on type {
    virtual {}
    stored {
        rate float64
    }

    @go marshal
}
`)
		liveSource := `Channel union on type {
    virtual {}
    stored {
        rate float64
    }

    action Rename {
        name string {
            @doc value "is the new name."
        }

        @doc value "renames the channel."
    }

    @go marshal
}
`
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, liveSource))
		Expect(merged).To(ContainSubstring("action Rename {"))
		Expect(merged).To(ContainSubstring("is the new name."))
		Expect(merged).To(ContainSubstring("renames the channel."))
		Expect(versions.MergeLive(ctx, r, chain, merged)).To(Equal(merged))
	})

	It("Should overwrite version-owned drift with chain resolution", func(
		ctx SpecContext,
	) {
		write("schemas/synnax/versions/channel/v0.oracle", `
Channel struct {
    name string {
        @doc value "names the channel."
    }

    @go marshal
}
`)
		liveSource := `Channel struct {
    name uint32 {
        @doc value "hand-edited doc."
    }
    extra bool

    @go marshal
}
`
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, liveSource))
		Expect(merged).To(ContainSubstring("name string"))
		Expect(merged).To(ContainSubstring("names the channel."))
		Expect(merged).ToNot(ContainSubstring("hand-edited"))
		// Field membership is version-owned: the live-only field drops.
		Expect(merged).ToNot(ContainSubstring("extra"))
	})

	It("Should project the resource type from the chain", func(ctx SpecContext) {
		write("schemas/synnax/versions/channel/v0.oracle", `
Channel struct {
    name string

    @go marshal
    @resource type "channel"
}
`)
		liveSource := `Channel struct {
    name string

    @go marshal
    @resource type "hand_edited"
}
`
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, liveSource))
		Expect(merged).To(ContainSubstring(`@resource type "channel"`))
		Expect(merged).ToNot(ContainSubstring("hand_edited"))
	})

	DescribeTable("Should project the removed members from the chain",
		func(ctx SpecContext, live string, want, absent []string) {
			write("schemas/synnax/versions/channel/v0.oracle", `
Mode enum {
    read = "read"

    @removed write "v1_drop_write_modes"
}
`)
			r, chain := resolver()
			merged := MustSucceed(versions.MergeLive(ctx, r, chain, live))
			for _, w := range want {
				Expect(merged).To(ContainSubstring(w))
			}
			for _, a := range absent {
				Expect(merged).ToNot(ContainSubstring(a))
			}
		},
		Entry("into a live file that lacks them", `Mode enum {
    read = "read"
}
`, []string{`@removed write "v1_drop_write_modes"`}, nil),
		Entry("over a live-only removal", `Mode enum {
    read = "read"

    @removed edit "v1_drop_edit_modes"
}
`, []string{`@removed write "v1_drop_write_modes"`}, []string{"edit"}),
	)

	DescribeTable("Should project @unknown drop from the chain",
		func(ctx SpecContext, chain, live string, dropped bool) {
			write("schemas/synnax/versions/channel/v0.oracle", chain)
			r, c := resolver()
			merged := MustSucceed(versions.MergeLive(ctx, r, c, live))
			if dropped {
				Expect(merged).To(ContainSubstring("@unknown drop"))
			} else {
				Expect(merged).ToNot(ContainSubstring("@unknown"))
			}
		},
		Entry("into a live file that lacks it", `Mode enum {
    read = "read"

    @unknown drop
}
`, `Mode enum {
    read = "read"
}
`, true),
		Entry("over a live-only domain", `Mode enum {
    read = "read"
}
`, `Mode enum {
    read = "read"

    @unknown drop
}
`, false),
	)

	It("Should reject a live resource type the chain does not have", func(
		ctx SpecContext,
	) {
		write("schemas/synnax/versions/channel/v0.oracle", `
Channel struct {
    name string

    @go marshal
}
`)
		liveSource := `Channel struct {
    name string

    @go marshal
    @resource type "channel"
}
`
		r, chain := resolver()
		Expect(versions.MergeLive(ctx, r, chain, liveSource)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"move @resource of Channel to schemas/synnax/versions/channel/v0.oracle",
			)),
		))
	})

	Describe("Erased docs", func() {
		const version = `
Mode enum {
    on  = 1
    off = 2
}

Payload struct {
    size int32
}

Event union on kind {
    named Payload
    inline {
        count int32
    }
}

Channel struct {
    name string

    @go marshal
}
`
		BeforeEach(func() {
			write("schemas/synnax/versions/channel/v0.oracle", version)
			write("schemas/x/filter.oracle", "String struct {\n    eq string?\n}\n")
			write("schemas/synnax/versions/channel/v1.oracle", `
import "schemas/x/filter"

Mode = v0.Mode
Payload = v0.Payload
Event = v0.Event

Key uint32

Channel struct {
    name string
    uses Mode

    @go marshal
}

Where filter Channel {
    name
}
`)
		})

		DescribeTable("Should reject a live doc the chain does not have",
			func(ctx SpecContext, live, path, file string) {
				r, chain := resolver()
				Expect(versions.MergeLive(ctx, r, chain, live)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("schemas/synnax/channel.oracle")),
					MatchError(ContainSubstring("move @doc of "+path+" to "+file)),
				))
			},
			Entry("on a struct", `Channel struct {
    name string
    uses Mode

    @doc value "is a channel."
    @go marshal
}
`, "Channel", "schemas/synnax/versions/channel/v1.oracle"),
			Entry("on a field", `Channel struct {
    name string {
        @doc value "names the channel."
    }
    uses Mode

    @go marshal
}
`, "Channel.name", "schemas/synnax/versions/channel/v1.oracle"),
			Entry("on an enum value in its defining version", `Mode enum {
    on = 1 {
        @doc value "turns it on."
    }
    off = 2
}
`, "Mode.on", "schemas/synnax/versions/channel/v0.oracle"),
			Entry("on a named union variant", `Event union on kind {
    named Payload {
        @doc value "is a named event."
    }
    inline {
        count int32
    }
}
`, "Event.named", "schemas/synnax/versions/channel/v0.oracle"),
			Entry("on an inline union variant field", `Event union on kind {
    named Payload
    inline {
        count int32 {
            @doc value "counts it."
        }
    }
}
`, "Event.inline.count", "schemas/synnax/versions/channel/v0.oracle"),
			Entry("on an inline union variant", `Event union on kind {
    named Payload
    inline {
        count int32

        @doc value "is an inline event."
    }
}
`, "Event.inline", "schemas/synnax/versions/channel/v0.oracle"),
			Entry("on a distinct type", `Key uint32 {
    @doc value "is a key."
}
`, "Key", "schemas/synnax/versions/channel/v1.oracle"),
			Entry("on a filter", `import "schemas/x/filter"

Where filter Channel {
    name

    @doc value "selects channels."
}
`, "Where", "schemas/synnax/versions/channel/v1.oracle"),
			Entry("on a filter line", `import "schemas/x/filter"

Where filter Channel {
    name {
        @doc value "matches by name."
    }
}
`, "Where.name", "schemas/synnax/versions/channel/v1.oracle"),
		)

		It("Should list every erased doc", func(ctx SpecContext) {
			r, chain := resolver()
			Expect(versions.MergeLive(ctx, r, chain, `Channel struct {
    name string {
        @doc value "names the channel."
    }
    uses Mode {
        @doc value "is the mode."
    }

    @go marshal
}
`)).Error().To(MatchError(ContainSubstring(
				"@doc of Channel.name, @doc of Channel.uses",
			)))
		})

		It("Should drop a removed declaration and its doc without an error", func(
			ctx SpecContext,
		) {
			r, chain := resolver()
			merged := MustSucceed(versions.MergeLive(ctx, r, chain, `Channel struct {
    name string
    uses Mode
    gone string {
        @doc value "is a removed field."
    }

    @go marshal
}
`))
			Expect(merged).ToNot(ContainSubstring("gone"))
		})

		It("Should keep the docs of live-only declarations", func(ctx SpecContext) {
			r, chain := resolver()
			merged := MustSucceed(versions.MergeLive(ctx, r, chain, `APIChannel struct {
    name string {
        @doc value "is a wire-only field."
    }

    @doc value "is a wire-only type."
}
`))
			Expect(merged).To(ContainSubstring("is a wire-only type."))
			Expect(merged).To(ContainSubstring("is a wire-only field."))
		})

		It("Should accept a live file that matches the chain", func(ctx SpecContext) {
			r, chain := resolver()
			first := MustSucceed(versions.MergeLive(ctx, r, chain, ""))
			Expect(versions.MergeLive(ctx, r, chain, first)).To(Equal(first))
		})
	})

	It("Should append chain members missing from the live file", func(
		ctx SpecContext,
	) {
		write("schemas/synnax/versions/channel/v0.oracle", `
Channel struct {
    name string
}

Added struct {
    key uint32
}
`)
		liveSource := `Channel struct {
    name string
}
`
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, liveSource))
		Expect(merged).To(ContainSubstring("Added struct"))
	})

	It("Should emit a skeleton for a chain with no live file", func(
		ctx SpecContext,
	) {
		write("schemas/synnax/versions/channel/v0.oracle", `
Channel struct {
    name string
}
`)
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, ""))
		Expect(merged).To(ContainSubstring("Copyright"))
		Expect(merged).To(ContainSubstring("Channel struct"))
	})

	It("Should keep the license year of the live file", func(ctx SpecContext) {
		write("schemas/synnax/versions/channel/v0.oracle", `
Channel struct {
    name string
}
`)
		header := "// Copyright 2019 Synnax Labs, Inc.\n//\n" +
			"// Use of this software is governed by the Business Source License " +
			"included in the file\n// licenses/BSL.txt.\n\n"
		liveSource := "Channel struct {\n    name string\n}\n"
		write("schemas/synnax/channel.oracle", header+liveSource)
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, liveSource))
		Expect(merged).To(HavePrefix(header))
	})

	It("Should leave the live source of an ended chain hand-owned", func(
		ctx SpecContext,
	) {
		write("schemas/synnax/versions/channel/v0.oracle", `
Channel struct {
    name string
}
`)
		write("schemas/synnax/versions/channel/v1.oracle", "// gone\n")
		r, chain := resolver()
		Expect(versions.MergeLive(ctx, r, chain, "Channel struct {\n}\n")).
			To(Equal(""))
	})

	It("Should resolve docs through alias lines to the definer", func(
		ctx SpecContext,
	) {
		write("schemas/synnax/versions/channel/v0.oracle", `
Channel struct {
    name string

    @doc value "is a channel."
}
`)
		write("schemas/synnax/versions/channel/v1.oracle", `
Channel = v0.Channel

Extra struct {
    key uint32
}
`)
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, ""))
		Expect(merged).To(ContainSubstring(`@doc value "is a channel."`))
		Expect(merged).To(ContainSubstring("Extra struct"))
	})

	It("Should reject an unparsable live source", func(ctx SpecContext) {
		write("schemas/synnax/versions/channel/v0.oracle", `
Channel struct {
    name string
}
`)
		r, chain := resolver()
		Expect(versions.MergeLive(ctx, r, chain, "Channel struct {{{\n")).Error().
			To(MatchError(ContainSubstring("failed to parse")))
	})

	It("Should import two resources of one namespace that the surface references", func(
		ctx SpecContext,
	) {
		write("schemas/x/versions/status/v0.oracle", "Code = int64\n")
		write("schemas/synnax/status.oracle", "Info struct {\n\tmessage string\n}\n")
		write("schemas/synnax/versions/channel/v0.oracle", `
import "schemas/x/versions/status/v0"

Holder struct {
	code status.Code
}
`)
		write("schemas/synnax/versions/channel/v1.oracle", `
import "schemas/synnax/status"

Holder = v0.Holder

Channel struct {
	key uuid @key
	info status.Info {
		@go marshal omit
	}

	@go marshal
}
`)
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, ""))
		Expect(merged).To(ContainSubstring(`import "schemas/synnax/status"`))
		Expect(merged).To(ContainSubstring(`import "schemas/x/status"`))
	})

	It("Should import each pin of one namespace that a version file imports", func(
		ctx SpecContext,
	) {
		write("schemas/x/versions/status/v0.oracle", "Code = int64\n")
		write("schemas/synnax/versions/status/v0.oracle", "Level = int32\n")
		write("schemas/synnax/versions/channel/v0.oracle", `
import "schemas/synnax/versions/status/v0"
import "schemas/x/versions/status/v0"

Channel struct {
	key uuid @key
	code status.Code
	level status.Level

	@go marshal
}
`)
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, ""))
		Expect(merged).To(ContainSubstring(`import "schemas/synnax/status"`))
		Expect(merged).To(ContainSubstring(`import "schemas/x/status"`))
	})

	It("Should import only the namespace the current surface references", func(
		ctx SpecContext,
	) {
		write("schemas/x/versions/status/v0.oracle", "Code = int64\n")
		write("schemas/x/status.oracle", "Code = int64\n")
		write("schemas/synnax/versions/status/v0.oracle", "Level = int64\n")
		write("schemas/synnax/status.oracle", "Level = int64\n")
		write("schemas/synnax/versions/channel/v0.oracle", `
import "schemas/x/versions/status/v0"

Channel struct {
	key uuid @key
	code status.Code

	@go marshal
}
`)
		write("schemas/synnax/versions/channel/v1.oracle", `
import "schemas/synnax/versions/status/v0"

Channel struct extends v0.Channel {
	code status.Level
}
`)
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, ""))
		Expect(merged).To(ContainSubstring(`import "schemas/synnax/status"`))
		Expect(merged).ToNot(ContainSubstring(`import "schemas/x/status"`))
		Expect(merged).To(ContainSubstring("code status.Level"))
	})

	Describe("Live imports", func() {
		BeforeEach(func() {
			write("schemas/x/versions/status/v0.oracle", "Code = int64\n")
			write("schemas/synnax/versions/status/v0.oracle", "Level = int64\n")
			write("schemas/synnax/status.oracle", "Level = int64\n")
			write("schemas/synnax/versions/channel/v0.oracle", `
import "schemas/synnax/versions/status/v0"

Channel struct {
	key uuid @key
	level status.Level

	@go marshal
}
`)
		})

		It("Should replace a live import whose namespace a dependency now takes", func(
			ctx SpecContext,
		) {
			live := `import "schemas/x/status"

Channel struct {
	key uuid @key
	level status.Code
}
`
			r, chain := resolver()
			merged := MustSucceed(versions.MergeLive(ctx, r, chain, live))
			Expect(merged).To(ContainSubstring(`import "schemas/synnax/status"`))
			Expect(merged).ToNot(ContainSubstring(`import "schemas/x/status"`))
		})

		It("Should keep a live import that a live-only declaration uses", func(
			ctx SpecContext,
		) {
			live := `import "schemas/x/label"
import "schemas/x/telem"

Channel struct {
	key uuid @key
}

Wire struct {
	span telem.TimeSpan
}
`
			r, chain := resolver()
			merged := MustSucceed(versions.MergeLive(ctx, r, chain, live))
			Expect(merged).To(ContainSubstring(`import "schemas/x/telem"`))
			Expect(merged).ToNot(ContainSubstring(`import "schemas/x/label"`))
		})

		It("Should keep two live imports of one namespace that live text uses", func(
			ctx SpecContext,
		) {
			live := `import "schemas/x/telem"
import "schemas/y/telem"

Channel struct {
	key uuid @key
}

Wire struct {
	span telem.TimeSpan
}
`
			r, chain := resolver()
			merged := MustSucceed(versions.MergeLive(ctx, r, chain, live))
			Expect(merged).To(ContainSubstring(`import "schemas/x/telem"`))
			Expect(merged).To(ContainSubstring(`import "schemas/y/telem"`))
		})

		It(
			"Should keep a live import that a live action uses in a taken namespace",
			func(
				ctx SpecContext,
			) {
				write("schemas/x/status.oracle", "Code = int64\n")
				live := `import "schemas/x/status"

Channel struct {
	key uuid @key
	level status.Level

	action SetCode {
		code status.Code
	}

	@go marshal
}
`
				r, chain := resolver()
				merged := MustSucceed(versions.MergeLive(ctx, r, chain, live))
				Expect(merged).To(ContainSubstring(`import "schemas/synnax/status"`))
				Expect(merged).To(ContainSubstring(`import "schemas/x/status"`))
				Expect(merged).To(ContainSubstring("code status.Code"))
			},
		)

		It("Should drop a live import whose live names the dependency declares", func(
			ctx SpecContext,
		) {
			write("schemas/x/status.oracle", "Code = int64\n")
			live := `import "schemas/x/status"

Channel struct {
	key uuid @key
	level status.Level

	action SetLevel {
		level status.Level
	}

	@go marshal
}
`
			r, chain := resolver()
			merged := MustSucceed(versions.MergeLive(ctx, r, chain, live))
			Expect(merged).To(ContainSubstring(`import "schemas/synnax/status"`))
			Expect(merged).ToNot(ContainSubstring(`import "schemas/x/status"`))
		})
	})

	It("Should carry live-owned enum value annotations", func(ctx SpecContext) {
		write("schemas/synnax/versions/channel/v0.oracle", `
Kind enum {
    linear = "linear"
    log = "log"
}

Level enum {
    low = 0
    high = 1
}

Channel struct {
    kind Kind
    level Level

    @go marshal
}
`)
		liveSource := `Kind enum {
    linear = "linear" {
        @ts label "Linear"
    }
    log = "log"
}

Level enum {
    low = 0
    high = 1
}

Channel struct {
    kind Kind
    level Level

    @go marshal
}
`
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, liveSource))
		Expect(merged).To(ContainSubstring(`@ts label "Linear"`))
		Expect(merged).To(MatchRegexp(`low +?= 0`))
		Expect(versions.MergeLive(ctx, r, chain, merged)).To(Equal(merged))
	})

	It("Should project unions, distincts, aliases, and defaults", func(
		ctx SpecContext,
	) {
		write("schemas/synnax/versions/channel/v0.oracle", `
Base struct {
    key uuid @key
}

Leaf struct {
    name string
}

Node union on variant {
    leaf Leaf
    inline {
        depth int64
    }

    @go marshal
}

Wide struct extends Base {
    node Node
    weight float64 = 1.5
    active bool = false
    count int64 = 2
    label string = "x"

    @go marshal
}

Span int64

Ref = Leaf
`)
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, ""))
		Expect(merged).To(ContainSubstring("Node union on variant {"))
		Expect(merged).To(ContainSubstring("leaf Leaf"))
		Expect(merged).To(ContainSubstring("depth int64"))
		Expect(merged).To(ContainSubstring("Wide struct extends Base {"))
		Expect(merged).To(ContainSubstring("= 1.5"))
		Expect(merged).To(ContainSubstring("= false"))
		Expect(merged).To(ContainSubstring("= 2"))
		Expect(merged).To(ContainSubstring(`= "x"`))
		Expect(merged).To(ContainSubstring("Span int64"))
		Expect(merged).To(ContainSubstring("Ref = Leaf"))
		Expect(versions.MergeLive(ctx, r, chain, merged)).To(Equal(merged))
	})

	It("Should strip the hand marker from a non-current definer", func(
		ctx SpecContext,
	) {
		write("schemas/synnax/versions/channel/v0.oracle", `
Key = uuid {
    @go hand
}
`)
		write("schemas/synnax/versions/channel/v1.oracle", `
Key = v0.Key

Channel struct {
    key Key @key

    @go hand
    @go marshal
}
`)
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, ""))
		Expect(strings.Count(merged, "@go hand")).To(Equal(1))
		Expect(merged).To(ContainSubstring("Key = uuid\n"))
	})

	It("Should import dependency live paths for pinned references", func(
		ctx SpecContext,
	) {
		write("schemas/x/versions/telem/v0.oracle", "TimeStamp = int64\n")
		write("schemas/x/telem.oracle", "TimeStamp = int64\n")
		write("schemas/synnax/versions/channel/v0.oracle", `
import "schemas/x/versions/telem/v0"

Channel struct {
    created telem.TimeStamp

    @go marshal
}
`)
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, ""))
		Expect(merged).To(ContainSubstring(`import "schemas/x/telem"`))
		Expect(merged).To(ContainSubstring("telem.TimeStamp"))
	})

	It("Should import the dependency a narrowing enum names", func(
		ctx SpecContext,
	) {
		write("schemas/x/versions/telem/v0.oracle", "Kind enum {\n    a = \"a\"\n}\n")
		write("schemas/x/telem.oracle", "Kind enum {\n    a = \"a\"\n}\n")
		write("schemas/synnax/versions/channel/v0.oracle", `
import "schemas/x/versions/telem/v0"

Kept enum of telem.Kind {
    a
}

Channel struct {
    kind Kept

    @go marshal
}
`)
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, ""))
		Expect(merged).To(ContainSubstring("Kept enum of telem.Kind"))
		Expect(merged).To(ContainSubstring(`import "schemas/x/telem"`))
	})

	It("Should import the dependency an inline union variant extends", func(
		ctx SpecContext,
	) {
		write(
			"schemas/x/versions/telem/v0.oracle",
			"Base struct {\n    port uint8\n}\n",
		)
		write("schemas/x/telem.oracle", "Base struct {\n    port uint8\n}\n")
		write("schemas/synnax/versions/channel/v0.oracle", `
import "schemas/x/versions/telem/v0"

Chan union on type {
    ai extends telem.Base { units string }

    @go marshal
}
`)
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, ""))
		Expect(merged).To(ContainSubstring("ai extends telem.Base"))
		Expect(merged).To(ContainSubstring(`import "schemas/x/telem"`))
	})

	It("Should qualify a dependency that shares the resource name", func(
		ctx SpecContext,
	) {
		write("schemas/x/versions/channel/v0.oracle", "Code = int64\n")
		write("schemas/x/channel.oracle", "Code = int64\n")
		write("schemas/synnax/versions/channel/v0.oracle", `
import "schemas/x/versions/channel/v0"

Channel struct {
    code channel.Code

    @go marshal
}
`)
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, ""))
		Expect(merged).To(ContainSubstring(`import "schemas/x/channel"`))
		Expect(merged).To(ContainSubstring("code channel.Code"))
	})
	It("Should project a filter definition and carry its live annotations", func(
		ctx SpecContext,
	) {
		write("schemas/x/filter.oracle", "String struct {\n    eq string?\n}\n")
		write("schemas/synnax/versions/channel/v0.oracle", `
import "schemas/x/filter"

Channel struct {
    key  uuid   {
        @key
    }
    name string
}

Where filter Channel {
    name {
        @doc value "matches channels by name."
    }

    @doc value "selects channels."
}
`)
		liveSource := `import "schemas/x/filter"

Channel struct {
    key  uuid   {
        @key
    }
    name string
}

Where filter Channel {
    name {
        @doc value "is stale."
    }

    @response type Channel
}
`
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, liveSource))
		Expect(merged).To(ContainSubstring("Where filter Channel {"))
		Expect(merged).To(ContainSubstring(`@doc value "matches channels by name."`))
		Expect(merged).ToNot(ContainSubstring("is stale."))
		Expect(merged).To(ContainSubstring(
			"    @doc value     \"selects channels.\"\n    @response type Channel\n",
		))
		Expect(merged).To(ContainSubstring(`import "schemas/x/filter"`))
		Expect(versions.MergeLive(ctx, r, chain, merged)).To(Equal(merged))
	})
	It("Should keep a constant of the live file", func(ctx SpecContext) {
		write("schemas/synnax/versions/channel/v0.oracle", `
Channel struct {
    key  uuid   {
        @key
    }
    name string
}
`)
		constant := `Names const string[] = ["time", "value"] {
    @doc value "holds the names that the Core reserves."
}
`
		liveSource := `Channel struct {
    key uuid {
        @key
    }
}

` + constant
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, liveSource))
		Expect(merged).To(ContainSubstring("    name string\n"))
		Expect(merged).To(ContainSubstring(constant))
		Expect(versions.MergeLive(ctx, r, chain, merged)).To(Equal(merged))
	})

	It("Should project a filter over a generic target as a plain reference", func(
		ctx SpecContext,
	) {
		write("schemas/x/filter.oracle", "Set struct<T> {\n    eq T?\n}\n")
		write("schemas/synnax/versions/channel/v0.oracle", `
import "schemas/x/filter"

Channel struct<Details?> {
    key     string  {
        @key
    }
    details Details
}

Where filter Channel {
    key
}
`)
		r, chain := resolver()
		merged := MustSucceed(versions.MergeLive(ctx, r, chain, ""))
		Expect(merged).To(ContainSubstring("Where filter Channel {"))
	})
})
