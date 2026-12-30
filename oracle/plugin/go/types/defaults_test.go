// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types_test

import (
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/go/types"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
)

var _ = Describe("SetDefaults and Validate generation", func() {
	var (
		loader   *MockFileLoader
		goPlugin *types.Plugin
	)
	BeforeEach(func() {
		loader = NewMockFileLoader()
		goPlugin = types.New(types.DefaultOptions())
	})

	It(
		"Should generate SetDefaults setting non-zero static defaults",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Level enum {
				h1 = "h1"
				h2 = "h2"
			}

			Cfg struct {
				rolling int32   = 1
				scale   float64 = 1.5
				name    string  = "untitled"
				level   Level   = LevelH2
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (c *Cfg) SetDefaults() {",
				"c.Rolling = 1",
				"c.Scale = 1.5",
				`c.Name = "untitled"`,
				"c.Level = LevelH2",
			)
		},
	)

	It("Should generate Validate asserting enum membership", func() {
		source := `
			@go output "core/pkg/service/x"

			Level enum {
				h1 = "h1"
				h2 = "h2"
			}

			Cfg struct {
				level Level = LevelH2
			}
		`
		resp := MustGenerate(source, "x", loader, goPlugin)
		ExpectContent(resp, "types.gen.go").ToContain(
			`"github.com/synnaxlabs/x/validate"`,
			"func (c Cfg) Validate() error {",
			`validate.New()`,
			"!c.Level.IsValid()",
		)
	})

	It("Should generate Validate asserting int enum membership", func() {
		source := `
			@go output "core/pkg/service/x"

			Size enum {
				one = 1
				four = 4
			}

			Cfg struct {
				size Size = one
			}

			Shape union on type {
				first { size Size? }
			}
		`
		resp := MustGenerate(source, "x", loader, goPlugin)
		ExpectContent(resp, "types.gen.go").ToBeValidGoSource().ToContain(
			`v.Ternaryf("size", !c.Size.IsValid(), "invalid size: %v", c.Size)`,
			"func (f FirstShape) Validate() error {",
			`v.Ternaryf("size", !f.Size.IsValid(), "invalid size: %v", *f.Size)`,
		)
	})

	It("Should fill an int enum default whose value is not 0", func() {
		source := `
			@go output "core/pkg/service/x"

			Size enum {
				one = 1
				four = 4
			}

			Cfg struct {
				size Size = one
			}
		`
		resp := MustGenerate(source, "x", loader, goPlugin)
		ExpectContent(resp, "types.gen.go").ToBeValidGoSource().ToContain(
			"func (c *Cfg) SetDefaults() {",
			"c.Size = SizeOne",
		)
	})

	It("Should not fill an int enum default whose value is 0", func() {
		source := `
			@go output "core/pkg/service/x"

			Priority enum {
				high = 1
				low = 0
			}

			Cfg struct {
				priority Priority = low
			}
		`
		resp := MustGenerate(source, "x", loader, goPlugin)
		ExpectContent(resp, "types.gen.go").ToNotContain("SetDefaults")
	})

	It(
		"Should not generate SetDefaults when every default equals the zero value",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Cfg struct {
				name  string = ""
				count int32 = 0
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToNotContain("SetDefaults")
		},
	)

	It(
		"Should key enum validation by the wire field name, not the Go name",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Level enum {
				h1 = "h1"
				h2 = "h2"
			}

			Cfg struct {
				label_level Level = LevelH2
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				`v.Ternaryf("label_level"`,
				"!c.LabelLevel.IsValid()",
				"invalid label_level: %v",
			)
		},
	)

	It(
		"Should key enum validation of a camelCase field by its wire name",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Level enum {
				h1 = "h1"
				h2 = "h2"
			}

			Cfg struct {
				labelLevel Level
				keyLevels  map<Level, string>
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"`json:\"label_level\" msgpack:\"label_level\"`",
				`v.Ternaryf("label_level", !c.LabelLevel.IsValid(), `+
					`"invalid label_level: %v", c.LabelLevel)`,
				`v.Ternaryf("key_levels", !key.IsValid(), `+
					`"invalid key_levels key: %v", key)`,
			)
		},
	)

	It(
		"Should validate an optional enum only when it is present",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Level enum {
				h1 = "h1"
				h2 = "h2"
			}

			Cfg struct {
				level Level?
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (c Cfg) Validate() error {",
				"if c.Level != nil {",
				`v.Ternaryf("level", !c.Level.IsValid(), "invalid level: %v", *c.Level)`,
			)
		},
	)

	It(
		"Should validate an optional enum of a union variant only when it is present",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Level enum {
				h1 = "h1"
				h2 = "h2"
			}

			Shape union on type {
				first { level Level? }
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToBeValidGoSource().ToContain(
				"func (f FirstShape) Validate() error {",
				"if f.Level != nil {",
				`v.Ternaryf("level", !f.Level.IsValid(), "invalid level: %v", *f.Level)`,
			)
		},
	)

	It(
		"Should validate each key of a map keyed by an enum",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Port enum {
				ain0 = "AIN0"
			}

			Ports = map<Port, uint32>

			Cfg struct {
				channels map<Port, uint32>
				aliased  Ports
			}

			Shape union on type {
				first { ports map<Port, uint32>? }
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToBeValidGoSource().ToContain(
				"func (c Cfg) Validate() error {",
				"for key := range c.Channels {",
				`v.Ternaryf("channels", !key.IsValid(), "invalid channels key: %v", key)`,
				"for key := range c.Aliased {",
				`v.Ternaryf("aliased", !key.IsValid(), "invalid aliased key: %v", key)`,
				"func (f FirstShape) Validate() error {",
				"for key := range f.Ports {",
				`v.Ternaryf("ports", !key.IsValid(), "invalid ports key: %v", key)`,
			)
		},
	)

	It(
		"Should widen the receiver when the type name would collide with the validator",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Level enum {
				h1 = "h1"
				h2 = "h2"
			}

			Volume struct {
				level Level = LevelH2
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (vo Volume) Validate() error {",
				`v := validate.New()`,
				"!vo.Level.IsValid()",
			)
		},
	)

	It(
		"Should widen the receiver when the type name would collide with a loop index",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Level enum {
				h1 = "h1"
			}

			Item struct {
				level Level
			}

			Index struct {
				items Item[]
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (in Index) Validate() error {",
				"in.Items[i].Validate()",
			)
		},
	)

	It(
		"Should escape a widened receiver that is a Go keyword",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Level enum {
				h1 = "h1"
			}

			Item struct {
				level Level
			}

			IfBlock struct {
				items Item[]
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToBeValidGoSource().
				ToContain("func (ifVal IfBlock) Validate() error {")
		},
	)

	It(
		"Should widen the receiver when the type name would collide with a check index",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Point struct {
				x float64
			}

			Index struct {
				points Point[] { @validate increasing x }
			}

			Inventory struct {
				points Point[] { @validate unique x }
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (in Index) Validate() error {",
				"return in.Points[i-1].X < in.Points[i].X",
				"func (in Inventory) Validate() error {",
				"return in.Points[i].X",
			)
		},
	)

	It(
		"Should widen the receiver when the type name would collide with a nested loop index",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Level enum {
				h1 = "h1"
			}

			Item struct {
				level Level
			}

			Items = Item[]

			Joint struct {
				grid Items[]
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (jo Joint) Validate() error {",
				"jo.Grid[i][j].Validate()",
			)
		},
	)

	It(
		"Should keep a one-letter j receiver when only a single loop declares an index",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Level enum {
				h1 = "h1"
			}

			Item struct {
				level Level
			}

			Job struct {
				items Item[]
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (j Job) Validate() error {",
				"j.Items[i].Validate()",
			)
		},
	)

	It(
		"Should generate SetDefaults on a struct that extends a base",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Base struct {
				rate float64 = 0.2
			}

			Cfg struct extends Base {
				mode string = "auto"
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (b *Base) SetDefaults() {",
				"b.Rate = 0.2",
				"func (c *Cfg) SetDefaults() {",
				"c.Base.SetDefaults()",
				`c.Mode = "auto"`,
			)
		},
	)

	It(
		"Should generate Validate on a struct that extends a base with an enum",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Level enum {
				h1 = "h1"
				h2 = "h2"
			}

			Base struct {
				level Level = LevelH2
			}

			Cfg struct extends Base {
				name string
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (b Base) Validate() error {",
				"func (c Cfg) Validate() error {",
				"v.Exec(c.Base.Validate)",
			)
		},
	)

	It(
		"Should fill inherited defaults directly on a flattened extends struct",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Base struct {
				rate float64 = 0.2
				age  int32
			}

			Cfg struct extends Base {
				-age
				mode string = "auto"
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (c *Cfg) SetDefaults() {",
				"c.Rate = 0.2",
				`c.Mode = "auto"`,
			)
		},
	)

	It(
		"Should leave a channel list on an extends struct to the element decode",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Base struct {
				rate float64 = 0.2
			}

			Channel struct {
				gain float64 = 1.5
			}

			Cfg struct extends Base {
				channels Channel[]
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToContain(
					"func (c *Cfg) SetDefaults() {\n\tc.Base.SetDefaults()\n}",
					"func (c *Channel) UnmarshalJSONFrom(",
				).
				ToNotContain("c.Channels")
		},
	)

	Describe("@validate skip", func() {
		It(
			"Should exclude a reference field from Validate recursion",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Item struct {
					label string {
						@validate required
					}
				}

				Range struct {
					name string {
						@validate required
					}
					parent Range? {
						@validate skip
					}
					item Item {
						@validate skip
					}
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				content := ExpectContent(resp, "types.gen.go")
				content.ToContain(
					"func (r Range) Validate() error {",
					`v.NotEmptyString("name", r.Name)`,
				)
				content.ToNotContain("r.Parent.Validate()", "r.Item.Validate()")
			},
		)
	})

	Describe("Struct-literal field defaults", func() {
		It(
			"Should set a nested component from a struct default after recursing",
			func() {
				source := `
				@go output "core/pkg/service/x"

				AxisKey enum { x1 = "x1" }

				Axis struct {
					key  AxisKey
					tick float64 = 75
				}

				Axes struct {
					x1 Axis = { key = AxisKeyX1 }
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (a *Axes) SetDefaults() {\n\ta.X1.SetDefaults()\n" +
						"\ta.X1.Key = AxisKeyX1\n}",
				)
			},
		)

		It("Should set a component that the struct inherits", func() {
			source := `
				@go output "core/pkg/service/x"

				Parent struct {
					p int32
				}

				Child struct extends Parent {
					c int32
				}

				Holder struct {
					x Child = { p = 5, c = 3 }
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (h *Holder) SetDefaults() {\n\th.X.P = 5\n\th.X.C = 3\n}",
			)
		})

		It("Should allocate an optional component before setting it", func() {
			source := `
				@go output "core/pkg/service/x"

				Inner struct {
					v int32
				}

				Axis struct {
					tick  int32?
					inner Inner?
				}

				Axes struct {
					x1 Axis = { tick = 5, inner = { v = 3 } }
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (a *Axes) SetDefaults() {\n" +
					"\t{\n\t\tvar v0 *int32\n\t\tv0 = new(int32(5))\n" +
					"\t\ta.X1.Tick = v0\n\t}\n" +
					"\t{\n\t\tvar v0 *Inner\n\t\tv0 = &Inner{}\n\t\tv0.V = 3\n" +
					"\t\ta.X1.Inner = v0\n\t}\n}",
			)
		})

		It("Should allocate an optional fixed-size array component", func() {
			source := `
				@go output "core/pkg/service/x"

				Axis struct {
					pts int32[2]?
				}

				Axes struct {
					x1 Axis = { pts = [1, 2] }
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"var v0 *[2]int32\n\t\tv0 = &[2]int32{1, 2}\n\t\ta.X1.Pts = v0",
			).ToBeValidGoSource()
		})

		It("Should ignore an all-zero struct default", func() {
			source := `
				@go output "core/pkg/service/x"

				Bounds struct {
					lower float64
					upper float64
				}

				Cfg struct {
					bounds Bounds = { lower = 0, upper = 0 }
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToNotContain("SetDefaults")
		})
	})

	Describe("Array field defaults", func() {
		It("Should fill a non-empty array default", func() {
			source := `
				@go output "core/pkg/service/x"

				Cfg struct {
					patterns string[]  = ["^cRIO.*", "^nown.*"]
					limits   float64[] = [0, 1.5]
					flags    bool[]    = [false, true]
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (c *Cfg) SetDefaults() {",
				`c.Patterns = []string{"^cRIO.*", "^nown.*"}`,
				"c.Limits = []float64{0, 1.5}",
				"c.Flags = []bool{false, true}",
			)
		})

		It("Should fill an array of enum variants", func() {
			source := `
				@go output "core/pkg/service/x"

				Level enum {
					h1 = "h1"
					h2 = "h2"
				}

				Cfg struct {
					levels Level[] = [LevelH2, LevelH1]
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"c.Levels = []Level{LevelH2, LevelH1}",
			)
		})

		It("Should fill an array default through an alias", func() {
			source := `
				@go output "core/pkg/service/x"

				Level enum {
					h1 = "h1"
					h2 = "h2"
				}

				Levels = Level[]

				Cfg struct {
					levels Levels = [h2, h1]
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"c.Levels = Levels{LevelH2, LevelH1}",
			)
		})

		It("Should fill an array default of objects", func() {
			source := `
				@go output "core/pkg/service/x"

				Tab struct { name string }

				Cfg struct { tabs Tab[] = [{ name = "a" }, { name = "b" }] }
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"v0 := Tab{}",
				`v0.Name = "a"`,
				"v1 := Tab{}",
				`v1.Name = "b"`,
				"c.Tabs = []Tab{v0, v1}",
			)
		})

		It(
			"Should bind a generic element's type arguments in an array default",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Box struct<T extends int64> { value T? }

				Cfg struct { boxes Box<int64>[] = [{ value = 7 }] }
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"v0 := Box[int64]{}",
					"v0.Value = new(int64(7))",
					"c.Boxes = []Box[int64]{v0}",
				)
			},
		)

		It(
			"Should bind a generic struct's type arguments in a struct default",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Mode enum {
					a = "a"
					b = "b"
				}

				Inner struct { name string }

				Box struct<T> { value T }

				Cfg struct {
					box   Box<Inner> = { value = { name = "x" } }
					mode  Box<Mode> = { value = b }
					names Box<string[]> = { value = ["y"] }
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					`c.Box.Value.Name = "x"`,
					"c.Mode.Value = ModeB",
					`c.Names.Value = []string{"y"}`,
				)
			},
		)

		It(
			"Should give a defaulted type parameter its default in a struct default",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Inner struct { name string }

				Box struct<T = Inner> { value T }

				Cfg struct {
					box  Box = { value = { name = "x" } }
					boxes Box[] = [{ value = { name = "y" } }]
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"Value Inner",
					`c.Box.Value.Name = "x"`,
					`v0.Value.Name = "y"`,
				)
			},
		)

		It(
			"Should give a defaulted type parameter its default in an array default",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Box struct<T extends int64 = int32> { value T? }

				Cfg struct { boxes Box[] = [{ value = 7 }] }
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"Value *int32",
					"v0 := Box{}",
					"v0.Value = new(int32(7))",
				)
			},
		)

		It("Should ignore an empty array default", func() {
			source := `
				@go output "core/pkg/service/x"

				Cfg struct {
					patterns string[] = []
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToNotContain("SetDefaults")
		})

		It("Should fill an array component of a struct default", func() {
			source := `
				@go output "core/pkg/service/x"

				Filter struct {
					patterns string[]
				}

				Cfg struct {
					filter Filter = { patterns = ["^a.*"] }
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				`c.Filter.Patterns = []string{"^a.*"}`,
			)
		})
	})

	Describe("Recursion into nested types", func() {
		It(
			"Should recurse SetDefaults into a nested struct field",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Inner struct { rolling int32 = 1 }
				Outer struct { inner Inner }
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (o *Outer) SetDefaults() {",
					"o.Inner.SetDefaults()",
				)
			},
		)

		It(
			"Should emit SetDefaults on a container that only nests a defaulted type",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Inner struct { rolling int32 = 1 }
				Outer struct {
					name  string
					inner Inner
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(
					resp,
					"types.gen.go",
				).ToContain("func (o *Outer) SetDefaults() {")
			},
		)

		It(
			"Should recurse Validate into a nested struct with a wire-name path segment",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Level enum { h1 = "h1" h2 = "h2" }
				Inner struct { level Level = LevelH2 }
				Outer struct { inner Inner }
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (o Outer) Validate() error {",
					`validate.PathedError(o.Inner.Validate(), "inner")`,
				)
			},
		)

		It(
			"Should index slice elements in a recursive Validate path",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Level enum { h1 = "h1" h2 = "h2" }
				Inner struct { level Level = LevelH2 }
				Outer struct { inners Inner[] }
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					`"strconv"`,
					`validate.PathedError(o.Inners[i].Validate(), "inners", strconv.Itoa(i))`,
				)
			},
		)

		It(
			"Should not emit a method when a nested struct has no non-zero defaults",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Inner struct { name string = "" }
				Outer struct { inner Inner }
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToNotContain("SetDefaults")
			},
		)

		It(
			"Should terminate generation for a self-referential type",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Node struct {
					weight int32 = 1
					child  Node?
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").
					ToContain(
						"func (n *Node) SetDefaults() {\n\tn.Weight = 1\n}",
						"func (n *Node) UnmarshalJSONFrom(",
					).
					ToNotContain("n.Child.SetDefaults()")
			},
		)

		It("Should recurse into the elements of a distinct slice", func() {
			source := `
				@go output "core/pkg/service/x"

				Level enum {
					h1 = "h1"
				}

				Param struct {
					level Level
				}

				Params Param[]

				Props struct {
					inputs Params
				}

				Node struct extends Props {
					name string
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (p Props) Validate() error {",
				"for i := range p.Inputs {",
				"p.Inputs[i].Validate()",
				"v.Exec(n.Props.Validate)",
			)
		})

		It("Should check the keys and values of a distinct map", func() {
			source := `
				@go output "core/pkg/service/x"

				Port enum {
					ain0 = "AIN0"
				}

				Level enum {
					h1 = "h1"
				}

				Param struct {
					level Level
				}

				Ports map<Port, uint32>

				ParamsByName map<string, Param>

				Holder struct {
					ports  Ports
					params ParamsByName
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToBeValidGoSource().ToContain(
				"func (h Holder) Validate() error {",
				"for key := range h.Ports {",
				`v.Ternaryf("ports", !key.IsValid(), "invalid ports key: %v", key)`,
				`validate.PathedError(value.Validate(), "params", key)`,
			)
		})

		It("Should turn each kind of map key into a string path segment", func() {
			source := `
				@go output "core/pkg/service/x"

				Port enum {
					ain0 = "AIN0"
				}

				Slot enum {
					first = 1
				}

				Name string

				Ident uuid

				Big uint64

				PortAlias Port

				Param struct {
					level float64 {
						@validate gt 0
					}
				}

				Holder struct {
					by_port map<Port, Param>
					by_slot map<Slot, Param>
					by_name map<Name, Param>
					by_index map<uint16, Param>
					by_key map<uuid, Param>
					by_ident map<Ident, Param>
					by_big map<Big, Param>
					by_port_alias map<PortAlias, Param>
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToBeValidGoSource().ToContain(
				`"strconv"`,
				`validate.PathedError(value.Validate(), "by_port", string(key))`,
				`validate.PathedError(value.Validate(), "by_slot", `+
					`strconv.FormatInt(int64(key), 10))`,
				`validate.PathedError(value.Validate(), "by_name", string(key))`,
				`validate.PathedError(value.Validate(), "by_index", `+
					`strconv.FormatUint(uint64(key), 10))`,
				`validate.PathedError(value.Validate(), "by_key", key.String())`,
				`validate.PathedError(value.Validate(), "by_ident", `+
					`uuid.UUID(key).String())`,
				`validate.PathedError(value.Validate(), "by_big", `+
					`strconv.FormatUint(uint64(key), 10))`,
				`validate.PathedError(value.Validate(), "by_port_alias", string(key))`,
			)
		})

		It("Should not recurse into a distinct struct, which has no methods", func() {
			source := `
				@go output "core/pkg/service/x"

				Level enum {
					h1 = "h1"
				}

				Param struct {
					level Level
				}

				Wrapped Param

				Holder struct {
					wrapped Wrapped
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToContain("type Wrapped Param").
				ToNotContain("Wrapped.Validate", "func (h Holder) Validate")
		})
	})

	Describe("@validate constraints", func() {
		It("Should guard the item loop of an absent optional fixed array", func() {
			source := `
				@go output "core/pkg/service/x"

				Pos = int32 { @validate min 1 }

				Item struct {
					fixed Pos[2]?
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"if it.Fixed != nil {\n\tfor i, item := range it.Fixed {",
			).ToBeValidGoSource()
		})

		It("Should check the item rules of a union variant field", func() {
			source := `
				@go output "core/pkg/service/x"

				Pos = int32 { @validate min 1 }

				Choice union on type {
					first {
						positions Pos[]
					}
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				`v.GreaterThanEq("positions."+strconv.Itoa(i), item, 1)`,
			).ToBeValidGoSource()
		})

		It(
			"Should keep an item pattern out of a file that only references the type",
			func() {
				loader.Add("schemas/other", `
				@go output "core/pkg/service/other"

				Slug = string { @validate pattern "^[a-z]+$" }

				Holder struct {
					slugs Slug[]
				}
			`)
				resp := MustGenerate(`
				import "schemas/other"

				@go output "core/pkg/service/x"

				Item struct {
					holder other.Holder
				}
			`, "x", loader, goPlugin)
				ExpectContent(resp, "x/types.gen.go").
					ToContain("type Item struct").
					ToNotContain("validatePattern")
			},
		)

		It("Should check the type rules of each item of a collection", func() {
			source := `
				@go output "core/pkg/service/x"

				Pos = int32 { @validate min 1 }
				Slug = string { @validate pattern "^[a-z]+$" }

				Item struct {
					positions Pos[]
					fixed     Pos[2]
					slugs     map<string, Slug>
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (it Item) Validate() error {",
				"for i, item := range it.Positions {",
				`v.GreaterThanEq("positions."+strconv.Itoa(i), item, 1)`,
				"for i, item := range it.Fixed {",
				"for key, item := range it.Slugs {",
				`v.Ternary("slugs."+key, !validatePattern0.MatchString(string(item)), `+
					`"must match ^[a-z]+$")`,
			).ToBeValidGoSource()
		})

		It("Should check the Go pattern of an item type", func() {
			source := `
				@go output "core/pkg/service/x"

				Pointer = string { @go validate pattern "^/" "starts with /" }

				Item struct {
					pointers Pointer[]
					named    map<string, Pointer>
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"for i, item := range it.Pointers {",
				`v.Ternary("pointers."+strconv.Itoa(i), `+
					`!validatePattern0.MatchString(string(item)), "starts with /")`,
				"for key, item := range it.Named {",
				`v.Ternary("named."+key, `+
					`!validatePattern0.MatchString(string(item)), "starts with /")`,
			).ToBeValidGoSource()
		})

		It("Should not call Validate for an item rule that has no item check", func() {
			source := `
				@go output "core/pkg/service/x"

				Key = uuid { @validate min 1 }

				Item struct {
					keys Key[]
				}

				Holder struct {
					item Item
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToNotContain("func (it Item) Validate() error {").
				ToNotContain("h.Item.Validate()")
		})

		It("Should emit NotEmptyString for a required string", func() {
			source := `
				@go output "core/pkg/service/x"

				Cfg struct {
					name string {
						@validate required
					}
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (c Cfg) Validate() error {",
				`v.NotEmptyString("name", c.Name)`,
			)
		})

		It("Should skip the later checks of an empty required string", func() {
			source := `
				@go output "core/pkg/service/x"

				Cfg struct {
					host string {
						@validate {
							required
							max_length 253
							pattern "^[a-z]+$" "lowercase only"
						}
					}
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"\tv.NotEmptyString(\"host\", c.Host)\n" +
					"\tif c.Host != \"\" {\n" +
					"\tv.MaxLength(\"host\", c.Host, 253)\n" +
					"\tv.Ternary(\"host\", " +
					"!validatePattern0.MatchString(string(c.Host)), " +
					"\"lowercase only\")\n" +
					"\t}\n",
			)
		})

		It("Should skip the later checks of an empty required list", func() {
			source := `
				@go output "core/pkg/service/x"

				Read struct {
					channel uint32
				}

				Cfg struct {
					reads Read[] {
						@validate required
						@validate unique channel
					}
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"\tv.NotEmptySlice(\"reads\", c.Reads)\n" +
					"\tif len(c.Reads) > 0 {\n" +
					"\tv.Unique(\"reads\", \"channel\", len(c.Reads), " +
					"func(i int) any { return c.Reads[i].Channel })\n" +
					"\t}\n",
			)
		})

		It("Should keep one nil guard on an optional string with min_length 1", func() {
			source := `
				@go output "core/pkg/service/x"

				Cfg struct {
					host string? {
						@validate {
							min_length 1
							max_length 8
						}
					}
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToContain(
					"\tif c.Host != nil {\n" +
						"\tv.NotEmptyString(\"host\", *c.Host)\n" +
						"\tv.MaxLength(\"host\", *c.Host, 8)\n" +
						"\t}\n",
				).
				ToNotContain(`*c.Host != ""`)
		})

		It("Should skip the later checks of an empty required variant string", func() {
			source := `
				@go output "core/pkg/service/x"

				Shape union on kind {
					named {
						name string {
							@validate {
								required
								max_length 8
							}
						}
					}
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"\tif n.Name != \"\" {\n\tv.MaxLength(\"name\", n.Name, 8)\n\t}\n",
			)
		})

		It(
			"Should classify a distinct numeric type by its primitive base",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Key uint32

				Cfg struct {
					rack Key {
						@validate min 1
					}
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					`v.GreaterThanEq("rack", c.Rack, 1)`,
				)
			},
		)

		It(
			"Should emit NonZero for a required numeric (distinct) type",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Key uint32

				Cfg struct {
					rack Key {
						@validate required
					}
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					`v.NonZero("rack", c.Rack)`,
				)
			},
		)

		It(
			"Should emit NonZero for a required uuid type",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Key = uuid

				Cfg struct {
					role Key {
						@validate required
					}
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").
					ToContain(`v.NonZero("role", c.Role)`).
					ToNotContain(`NotEmptyString`)
			},
		)

		It("Should check a present optional uuid for non_nil", func() {
			source := `
				@go output "core/pkg/service/x"

				Cfg struct {
					role uuid? {
						@validate non_nil
					}
					owner uuid?
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToContain(`v.NonZero("role", *c.Role)`).
				ToNotContain(`v.NonZero("owner"`)
		})

		It("Should emit NotEmptySlice for a required list", func() {
			source := `
				@go output "core/pkg/service/x"

				Broker struct {
					host string
				}

				Cfg struct {
					brokers Broker[] {
						@validate required
					}
					tags string[]? {
						@validate required
					}
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToContain(`v.NotEmptySlice("brokers", c.Brokers)`).
				ToNotContain(`NotEmptySlice("tags"`)
		})

		It("Should apply the rules of a field's alias type", func() {
			source := `
				@go output "core/pkg/service/x"

				Decimal = float64 {
					@validate min 0
					@validate max 1
				}

				Cfg struct {
					size Decimal
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				`v.GreaterThanEq("size", c.Size, 0)`,
				`v.LessThanEq("size", c.Size, 1)`,
			)
		})

		It(
			"Should apply the rules of each type in a distinct and alias chain",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Rate float64 {
					@validate min 0
				}

				Hz = Rate {
					@validate max 100
				}

				Cfg struct {
					rate Hz
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					`v.GreaterThanEq("rate", c.Rate, 0)`,
					`v.LessThanEq("rate", c.Rate, 100)`,
				)
			},
		)

		It("Should refuse a non-finite value in a field with a finite rule", func() {
			source := `
				@go output "core/pkg/service/x"

				Cfg struct {
					value float64 { @validate finite }
					limit float64? { @validate finite }
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				`v.Finite("value", c.Value)`,
				"if c.Limit != nil {\n\tv.Finite(\"limit\", *c.Limit)",
			)
		})

		It("Should check that a field is less than another field", func() {
			source := `
				@go output "core/pkg/service/x"

				Range struct {
					min float64 {
						@go validate lt max
					}
					max float64
					low int32 {
						@go validate lt high "low must be below high"
					}
					high int32
					lower uint32 {
						@go validate lt upper
					}
					upper uint32 {
						@go name "UpperBound"
					}
				}

				Holder struct extends Range {
					name string
				}

				Shape union on kind {
					ranged extends Range {
						label string
					}
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				`v.Ternary("min", !(r.Min < r.Max), "must be less than max")`,
				`v.Ternary("low", !(r.Low < r.High), "low must be below high")`,
				`v.Ternary("lower", !(r.Lower < r.UpperBound), "must be less than upper")`,
				`v.Exec(h.Range.Validate)`,
				`v.Exec(r.Range.Validate)`,
			)
		})

		It("Should check an lt rule in a struct whose type parameters have defaults",
			func() {
				source := `
					@go output "core/pkg/service/x"

					Range struct<T extends numeric = float64> {
						lower T {
							@go validate lt upper
						}
						upper T
					}

					Holder struct {
						range Range
					}
				`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"Lower float64",
					`v.Ternary("lower", !(r.Lower < r.Upper), "must be less than upper")`,
					`h.Range.Validate()`,
				)
			},
		)

		It("Should check a rule on a field typed by a defaulted type parameter",
			func() {
				source := `
					@go output "core/pkg/service/x"

					Range struct<T extends numeric = float64> {
						lower T {
							@validate min 0
						}
					}

					Holder struct {
						range Range
					}
				`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (r Range) Validate() error {",
					`v.GreaterThanEq("lower", r.Lower, 0)`,
					`h.Range.Validate()`,
				)
			},
		)

		It("Should fill the defaults of a struct whose type parameters have defaults",
			func() {
				source := `
					@go output "core/pkg/service/x"

					Range struct<T extends numeric = float64> {
						lower T = 1
						upper T = 2 {
							@default group "ends"
						}
						floor T = 0 {
							@default group "ends"
						}
					}

					Holder struct {
						range Range
					}
				`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"h.Range.SetUngroupedDefaults()",
					"h.Range.DefaultGroups()",
				)
			},
		)

		It("Should leave the lt check of a restated default to the embedded struct",
			func() {
				source := `
					@go output "core/pkg/service/x"

					Range struct {
						min float64 {
							@go validate lt max
						}
						max float64
					}

					Shape union on kind {
						tuned extends Range {
							min float64 = 2
						}
					}
				`
				resp := MustGenerate(source, "x", loader, goPlugin)
				content := string(resp.Files[0].Content)
				Expect(strings.Count(content, `v.Ternary("min"`)).To(Equal(1))
				ExpectContent(
					resp,
					"types.gen.go",
				).ToContain(`v.Exec(t.Range.Validate)`)
			},
		)

		It("Should check that a string matches a pattern", func() {
			source := `
				@go output "core/pkg/service/x"

				Device struct {
					identifier string {
						@go validate pattern "^$|^[a-z]+$" "lowercase only"
					}
					name string {
						@go validate pattern "^[A-Z]"
					}
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				`"regexp"`,
				"var validatePattern0 = regexp.MustCompile(\"^$|^[a-z]+$\")",
				"var validatePattern1 = regexp.MustCompile(\"^[A-Z]\")",
				"v.Ternary(\"identifier\", "+
					"!validatePattern0.MatchString(string(d.Identifier)), "+
					"\"lowercase only\")",
				"v.Ternary(\"name\", "+
					"!validatePattern1.MatchString(string(d.Name)), "+
					"\"must match ^[A-Z]\")",
			)
		})

		It("Should check a portable @validate pattern", func() {
			source := `
				@go output "core/pkg/service/x"

				Device struct {
					identifier string {
						@validate pattern "^[a-z]+$" "lowercase only"
					}
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"var validatePattern0 = regexp.MustCompile(\"^[a-z]+$\")",
				"v.Ternary(\"identifier\", "+
					"!validatePattern0.MatchString(string(d.Identifier)), "+
					"\"lowercase only\")",
			)
		})

		It("Should check the @validate pattern of a field's type", func() {
			source := `
				@go output "core/pkg/service/x"

				Host = string { @validate pattern "^[a-z]+$" }

				Device struct {
					host Host
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"var validatePattern0 = regexp.MustCompile(\"^[a-z]+$\")",
				"v.Ternary(\"host\", "+
					"!validatePattern0.MatchString(string(d.Host)), "+
					"\"must match ^[a-z]+$\")",
			)
		})

		It("Should check the pattern that the type of a field sets", func() {
			source := `
				@go output "core/pkg/service/x"

				Pointer = string {
					@go validate pattern "^/" "starts with /"
				}

				Device struct {
					pointer Pointer
					backup Pointer?
				}

				Child struct extends Device {
					pointer Pointer = "/a"
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			content := string(resp.Files[0].Content)
			Expect(strings.Count(content, "regexp.MustCompile(")).To(Equal(1))
			Expect(strings.Count(content, `v.Ternary("pointer"`)).To(Equal(1))
			ExpectContent(resp, "types.gen.go").ToContain(
				"v.Ternary(\"pointer\", "+
					"!validatePattern0.MatchString(string(d.Pointer)), "+
					"\"starts with /\")",
				"v.Ternary(\"backup\", "+
					"!validatePattern0.MatchString(string(*d.Backup)), "+
					"\"starts with /\")",
			)
		})

		It("Should check the pattern that the type of a variant field sets", func() {
			source := `
				@go output "core/pkg/service/x"

				Pointer = string {
					@go validate pattern "^/" "starts with /"
				}

				Field union on kind {
					json {
						pointer Pointer
					}
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"var validatePattern0 = regexp.MustCompile(\"^/\")",
				"v.Ternary(\"pointer\", "+
					"!validatePattern0.MatchString(string(j.Pointer)), "+
					"\"starts with /\")",
			)
		})

		It("Should check the pattern of an optional string only when present", func() {
			source := `
				@go output "core/pkg/service/x"

				Device struct {
					identifier string? {
						@go validate pattern "^[a-z]+$" "lowercase only"
					}
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"if d.Identifier != nil {",
				"v.Ternary(\"identifier\", "+
					"!validatePattern0.MatchString(string(*d.Identifier)), "+
					"\"lowercase only\")",
			)
		})

		It("Should check a pattern in an inline variant once per regex", func() {
			source := `
				@go output "core/pkg/service/x"

				Base struct {
					name string {
						@go validate pattern "^[a-z]+$"
					}
				}

				Restated struct extends Base {
					name string = "a"
				}

				Own struct extends Base {
					name string = "a" {
						@go validate pattern "^[A-Z]+$"
					}
				}

				Shape union on kind {
					labeled {
						label string {
							@go validate pattern "^[a-z]+$"
						}
					}
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			content := string(resp.Files[0].Content)
			Expect(strings.Count(content, "regexp.MustCompile(")).To(Equal(2))
			Expect(strings.Count(content, `v.Ternary("name"`)).To(Equal(2))
			ExpectContent(resp, "types.gen.go").ToContain(
				"!validatePattern1.MatchString(string(o.Name))",
				"!validatePattern0.MatchString(string(l.Label))",
				"v.Exec(r.Base.Validate)",
			)
		})

		It("Should leave a restated nested default to the embedded struct", func() {
			source := `
				@go output "core/pkg/service/x"

				Bounds struct {
					lower float64 {
						@go validate lt upper
					}
					upper float64
				}

				Range struct {
					bounds Bounds = { lower = 0, upper = 1 }
				}

				Shape union on kind {
					tuned extends Range {
						bounds = { lower = 2, upper = 3 }
					}
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			content := string(resp.Files[0].Content)
			Expect(strings.Count(content, "Bounds.Validate()")).To(Equal(1))
			ExpectContent(resp, "types.gen.go").ToContain(`v.Exec(t.Range.Validate)`)
		})

		It("Should leave a restated field's portable pattern to its parent", func() {
			source := `
				@go output "core/pkg/service/x"

				Base struct {
					name string {
						@validate pattern "^[a-z]+$"
					}
				}

				Restated struct extends Base {
					name string = "a"
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			content := string(resp.Files[0].Content)
			Expect(strings.Count(content, "regexp.MustCompile(")).To(Equal(1))
			Expect(strings.Count(content, `v.Ternary("name"`)).To(Equal(1))
			ExpectContent(resp, "types.gen.go").ToContain("v.Exec(r.Base.Validate)")
		})

		It("Should check a restated field's own lt rule", func() {
			source := `
				@go output "core/pkg/service/x"

				Range struct {
					min float64 {
						@go validate lt max
					}
					max float64
				}

				Child struct extends Range {
					min float64 {
						@go validate lt limit
					}
					limit float64
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				`v.Ternary("min", !(c.Min < c.Limit), "must be less than limit")`,
				`v.Exec(c.Range.Validate)`,
			)
		})

		It(
			"Should merge a field's rules with its type's rules",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Decimal = float64 {
					@validate min 0
					@validate max 1
				}

				Cfg struct {
					size Decimal {
						@validate gt 0
					}
					loose Decimal {
						@validate max 5
					}
					tight Decimal {
						@validate max 0.5
					}
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					`v.GreaterThan("size", c.Size, 0)`,
					`v.LessThanEq("size", c.Size, 1)`,
					`v.LessThanEq("loose", c.Loose, 1)`,
					`v.LessThanEq("tight", c.Tight, 0.5)`,
				).ToNotContain(
					`v.GreaterThanEq("size", c.Size, 0)`,
					`v.LessThanEq("loose", c.Loose, 5)`,
					`v.LessThanEq("tight", c.Tight, 1)`,
				)
			},
		)

		It(
			"Should keep a field's minimum length when its type is required",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Name = string {
					@validate required
				}

				Cfg struct {
					name Name {
						@validate min_length 3
					}
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").
					ToContain(`v.MinLength("name", c.Name, 3)`).
					ToNotContain(`v.NotEmptyString("name"`)
			},
		)

		It(
			"Should leave type rules on an inherited field to the embedded parent",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Rate float64 {
					@validate min 0
				}

				Base struct {
					rate Rate = 1
				}

				Cfg struct extends Base {
					rate Rate = 5
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").
					ToContain(
						`v.GreaterThanEq("rate", b.Rate, 0)`,
						"v.Exec(c.Base.Validate)",
					).
					ToNotContain(`v.GreaterThanEq("rate", c.Rate, 0)`)
			},
		)

		It("Should require a field whose type is required", func() {
			source := `
				@go output "core/pkg/service/x"

				Name = string {
					@validate required
				}

				Cfg struct {
					name     Name
					nickname Name?
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToContain(`v.NotEmptyString("name", c.Name)`).
				ToNotContain(`v.NotEmptyString("nickname"`)
		})

		It("Should emit GreaterThan for a numeric gt", func() {
			source := `
				@go output "core/pkg/service/x"

				Cfg struct {
					rate float64 {
						@validate gt 0.5
					}
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToContain(`v.GreaterThan("rate", c.Rate, 0.5)`).
				ToNotContain(`GreaterThanEq`)
		})

		It("Should emit LessThanEq for a numeric max", func() {
			source := `
				@go output "core/pkg/service/x"

				Cfg struct {
					level int32 {
						@validate max 17
					}
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				`v.LessThanEq("level", c.Level, 17)`,
			)
		})

		It(
			"Should bound an optional number only when it is present",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Cfg struct {
					level int32? {
						@validate min 0
						@validate max 17
					}
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					`v.GreaterThanEq("level", *c.Level, 0)`,
					`v.LessThanEq("level", *c.Level, 17)`,
				)
			},
		)

		It(
			"Should not require an optional field to be present",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Cfg struct {
					name string? {
						@validate required
					}
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToNotContain("NotEmptyString")
			},
		)

		It(
			"Should accept an empty string for a zero minimum length",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Cfg struct {
					name string? {
						@validate min_length 0
					}
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToNotContain("Validate()")
			},
		)

		It(
			"Should check string lengths with the validator methods",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Cfg struct {
					name string {
						@validate {
							min_length 2
							max_length 64
						}
					}
					alias string? {
						@validate max_length 64
					}
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					`v.MinLength("name", c.Name, 2)`,
					`v.MaxLength("name", c.Name, 64)`,
					`v.MaxLength("alias", *c.Alias, 64)`,
				)
			},
		)

		It("Should check a byte bound and a unique key in Validate", func() {
			source := `
				@go output "core/pkg/service/x"

				Read struct {
					node    string { @validate max_bytes 4096 }
					channel uint32
				}

				Cfg struct {
					reads Read[] { @validate unique channel }
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				`v.MaxBytes("node", r.Node, 4096)`,
				`v.Unique("reads", "channel", len(c.Reads), func(i int) any { return c.Reads[i].Channel })`,
			)
		})

		It("Should check a list length and increasing items in Validate", func() {
			source := `
				@go output "core/pkg/service/x"

				Point struct {
					x float64
				}

				Cfg struct {
					points Point[] {
						@validate min_length 2
						@validate increasing x
					}
					coeffs float64[] {
						@validate min_length 1
						@validate increasing
					}
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				`v.MinItems("points", c.Points, 2)`,
				`v.Increasing("points", "x", len(c.Points), func(i int) bool { return c.Points[i-1].X < c.Points[i].X })`,
				`v.NotEmptySlice("coeffs", c.Coeffs)`,
				`v.Increasing("coeffs", "", len(c.Coeffs), func(i int) bool { return c.Coeffs[i-1] < c.Coeffs[i] })`,
			)
		})

		Describe("lte", func() {
			It("Should fit absent defaults after the decode and check a save", func() {
				source := `
					@go output "core/pkg/service/x"

					Base struct {
						sample_rate float64 = 10 {
							@validate gt  0
							@validate max 1000
						}
						stream_rate float64 = 5 {
							@validate lte sample_rate
							@validate min 0
							@validate max 1000
						}
					}

					Child struct extends Base {
						sample_rate float64 = 50
						stream_rate float64 = 25
						name        string
					}
				`
				resp := MustGenerate(source, "x", loader, goPlugin)
				const decode = `
	var pair0 defaults.AtMost[float64]
	if fresh {
		pair0 = defaults.UnsetAtMost(&c.StreamRate, &c.SampleRate)
	}
	if err := %s; err != nil {
		return err
	}
	pair0.Fill(func(v float64) bool {
		return v >= 0 && v <= 1000 && v > 0
	})
	return nil`
				ExpectContent(resp, "types.gen.go").ToContain(
					`	fresh := reflect.ValueOf(*c).IsZero()
	if fresh {
		c.SetDefaults()
	}`+fmt.Sprintf(decode, "json.UnmarshalDecode(dec, (*plain)(c))"),
					fmt.Sprintf(decode, "dec.Decode((*plain)(c))"),
					`func (b Base) ValidateSave() error {
	v := validate.New()
	v.TernaryLinked(
		"stream_rate",
		b.StreamRate > b.SampleRate,
		"must be less than or equal to the sample rate",
		"sample_rate",
	)
	return v.Error()
}`,
				).ToNotContain(
					`func (b *Base) UnmarshalJSONFrom`,
					`func (c Child) ValidateSave`,
				)
			})
		})

		Describe("max_samples_per_read", func() {
			It("Should check the samples of the struct items that count", func() {
				source := `
					@go output "core/pkg/service/x"

					Chan struct {
						disabled bool = false
					}

					Cfg struct {
						sample_rate float64
						stream_rate float64
						channels    Chan[]

						@validate max_samples_per_read 100 sample_rate stream_rate channels unless disabled
					}

					All struct {
						sample_rate float64
						stream_rate float64
						channels    Chan[]

						@validate max_samples_per_read 100 sample_rate stream_rate channels
					}
				`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					`func (c Cfg) Validate() error {`,
					`v.MaxSamplesPerRead(
		"sample_rate",
		float64(c.SampleRate),
		float64(c.StreamRate),
		len(c.Channels),
		func(i int) bool { return !c.Channels[i].Disabled },
		100,
		"must be at most 100 times the stream rate, divided by the number of channels that are not disabled, or by 1 when there are none",
	)`,
					`func (a All) Validate() error {`,
					`		len(a.Channels),
		nil,
		100,`,
				)
			})

			It("Should read the flag of union items through their base", func() {
				source := `
					@go output "core/pkg/service/x"

					Base struct {
						enabled bool
					}

					Chan union on type extends Base {
						a {}
						b {}
					}

					Cfg struct {
						sample_rate float64
						stream_rate float64
						channels    Chan[]

						@validate max_samples_per_read 100 sample_rate stream_rate channels if enabled
					}
				`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					`func(i int) bool { return c.Channels[i].Base().Enabled },`,
				)
			})

			It("Should switch on the variant of union items with no base", func() {
				source := `
					@go output "core/pkg/service/x"

					Base struct {
						disabled bool = false
						port     uint16
					}

					Chan union on type extends Base {
						a {}
						b { -port }
					}

					Cfg struct {
						sample_rate float64
						stream_rate float64
						channels    Chan[]

						@validate max_samples_per_read 100 sample_rate stream_rate channels unless disabled
					}
				`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					`		func(i int) bool {
			switch item := c.Channels[i].Variant.(type) {
			case AChan:
				return !item.Disabled
			case BChan:
				return !item.Disabled
			}
			return true
		},`,
				)
			})
		})

		It("Should check each unique rule of a list", func() {
			source := `
				@go output "core/pkg/service/x"

				Read struct {
					key     string
					channel uint32
				}

				Cfg struct {
					reads Read[] {
						@validate unique channel
						@validate unique key
					}
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				`v.Unique("reads", "channel", len(c.Reads), func(i int) any { return c.Reads[i].Channel })`,
				`v.Unique("reads", "key", len(c.Reads), func(i int) any { return c.Reads[i].Key })`,
			)
		})

		It("Should check a multiple_of step for each kind of number", func() {
			source := `
				@go output "core/pkg/service/x"

				Span int64

				Cfg struct {
					count int32 { @validate multiple_of 4 }
					keep_alive Span { @validate multiple_of 1000 }
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				`v.MultipleOf("count", c.Count, 4)`,
				`v.MultipleOf("keep_alive", c.KeepAlive, 1000)`,
			)
		})

		It(
			"Should check a bytes min length with the byte counting validator method",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Cfg struct {
					data bytes {
						@validate min_length 1
					}
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").
					ToContain(`v.MinBytes("data", c.Data, 1)`).
					ToNotContain("v.MinLength", "v.NotEmptyString")
			},
		)

		It(
			"Should check an optional bytes field without dereferencing it",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Cfg struct {
					data bytes? {
						@validate min_length 1
					}
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					`if c.Data != nil {`,
					`v.MinBytes("data", c.Data, 1)`,
				)
			},
		)

		It(
			"Should recurse into a nested type that only has a constraint",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Inner struct {
					name string {
						@validate required
					}
				}
				Outer struct { inner Inner }
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (o Outer) Validate() error {",
					`validate.PathedError(o.Inner.Validate(), "inner")`,
				)
			},
		)
	})

	Describe("Recursion into union variants", func() {
		const source = `
			@go output "core/pkg/service/x"

			Notation enum { standard = "standard" scientific = "scientific" }

			LinearParams struct {
				slope    int32    = 1
				notation Notation = NotationStandard
			}
			NoneParams struct {}

			Scale union on type {
				linear LinearParams
				none   NoneParams
			}

			Container struct { scale Scale }
		`

		It(
			"Should emit SetDefaults on the variant carrying a defaulted payload",
			func() {
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (l *LinearScale) SetDefaults() {",
					"l.LinearParams.SetDefaults()",
				)
			},
		)

		It(
			"Should emit Validate on the variant without a path segment for the promoted embed",
			func() {
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (l LinearScale) Validate() error {",
					"v.Exec(l.LinearParams.Validate)",
				)
			},
		)

		It(
			"Should give the union wrapper no SetDefaults",
			func() {
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").
					ToNotContain("func (u *Scale) SetDefaults()")
			},
		)

		It(
			"Should dispatch the wrapper Validate on the active variant",
			func() {
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (u Scale) Validate() error {",
					`v.Ternary("type", u.Variant == nil, "required")`,
					"case LinearScale:",
					"v.Exec(variant.Validate)",
				)
			},
		)

		It(
			"Should leave a union field to the union decode",
			func() {
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").
					ToNotContain("func (c *Container) SetDefaults()")
			},
		)
	})

	Describe("Union without a variant", func() {
		const source = `
			@go output "core/pkg/service/x"

			Window union on variant {
				tumbling {}
				sliding {}
			}

			Windows = Window[]

			Rate struct { hz int32 = 1 }

			Rates = Rate[]

			Holder struct { window Window }

			Shape union on kind {
				grid {
					cells Windows[]
					rates Rates[]
				}
				held Holder
			}

			Container struct {
				window    Window
				fallback  Window?
				windows   Window[]
				named     Windows
				grid      Windows[]
				by_name   map<string, Window>
				rates     Rates
				rate_grid Rates[]
			}
		`

		It(
			"Should reject a union without a variant when no variant validates",
			func() {
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (u Window) Validate() error {\n" +
						"\tv := validate.New()\n" +
						"\tv.Ternary(\"variant\", u.Variant == nil, \"required\")\n" +
						"\treturn v.Error()\n}",
				)
			},
		)

		It(
			"Should validate required, optional, array, and aliased array union fields",
			func() {
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (c Container) Validate() error {",
					`validate.PathedError(c.Window.Validate(), "window")`,
					"if c.Fallback != nil {",
					`validate.PathedError(c.Fallback.Validate(), "fallback")`,
					`validate.PathedError(c.Windows[i].Validate(), "windows", `+
						`strconv.Itoa(i))`,
					`validate.PathedError(c.Named[i].Validate(), "named", `+
						`strconv.Itoa(i))`,
					"for j := range c.Grid[i] {",
					`validate.PathedError(c.Grid[i][j].Validate(), "grid", `+
						`strconv.Itoa(i), strconv.Itoa(j))`,
					`validate.PathedError(value.Validate(), "by_name", key)`,
				)
			},
		)

		It(
			"Should recurse nested arrays in an inline variant",
			func() {
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (g GridShape) Validate() error {",
					`validate.PathedError(g.Cells[i][j].Validate(), "cells", `+
						`strconv.Itoa(i), strconv.Itoa(j))`,
				)
			},
		)

		It(
			"Should validate a variant whose payload holds a union",
			func() {
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (h HeldShape) Validate() error {",
					"v.Exec(h.Holder.Validate)",
					"case HeldShape:",
				)
			},
		)
	})

	Describe("Inline union variants with own defaults", func() {
		const source = `
			@go output "core/pkg/service/x"

			Kind enum { number = "number" text = "text" }

			Field union on type {
				static {
					kind Kind = KindNumber
					name string {
						@validate min_length 2
					}
					rate float64 {
						@validate gt 0
					}
				}
				generated {}
			}

			Container struct { fields Field[] }
		`

		It(
			"Should fill and validate inline fields on the variant",
			func() {
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (s *StaticField) SetDefaults() {",
					"s.Kind = KindNumber",
					"func (s StaticField) Validate() error {",
					"!s.Kind.IsValid()",
				)
			},
		)

		It(
			"Should emit constraint checks for inline variant fields",
			func() {
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					`v.MinLength("name", s.Name, 2)`,
					`v.GreaterThan("rate", s.Rate, 0)`,
				)
			},
		)

		It(
			"Should dispatch the wrapper Validate the container recurses into",
			func() {
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").
					ToContain("func (u Field) Validate() error {").
					ToNotContain("func (c *Container) SetDefaults()")
			},
		)
	})

	Describe("Union-typed field defaults", func() {
		const source = `
			@go output "core/pkg/service/x"

			CJC union on source {
				built_in {}
				const_val {
					val float64 = 0
				}
			}

			Item struct { cjc CJC = const_val }
		`

		It(
			"Should fill the nil variant with the defaulted one",
			func() {
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (i *Item) SetDefaults() {",
					"i.CJC.Variant = ConstValCJC{}",
				)
			},
		)

		It(
			"Should recurse into the filled variant so its own defaults land",
			func() {
				withVariantDefault := `
					@go output "core/pkg/service/x"

					CJC union on source {
						built_in {}
						const_val {
							val float64 = 25
						}
					}

					Item struct { cjc CJC = const_val }
				`
				resp := MustGenerate(withVariantDefault, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (c *ConstValCJC) SetDefaults() {\n\tc.Val = 25\n}",
					"v0 := ConstValCJC{}\n\t\tv0.SetDefaults()\n\t\ti.CJC.Variant = v0",
				)
			},
		)

		It("Should fill the nil variant from an object literal", func() {
			literal := `
				@go output "core/pkg/service/x"

				CJC union on source {
					built_in {}
					const_val {
						val float64 = 0
					}
				}

				Item struct { cjc CJC = { source = "const_val", val = 5 } }
			`
			resp := MustGenerate(literal, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"v0 := ConstValCJC{}",
				"v0.Val = 5",
				"i.CJC.Variant = v0",
			)
		})

		It("Should parse a uuid key that a union literal sets", func() {
			resp := MustGenerate(`
				@go output "core/pkg/service/x"

				Key = uuid

				Ref union on type {
					named {
						key Key
					}
					fixed {
						size uint8
					}
				}

				Title struct {
					style Ref = {
						type = "named",
						key = "7b0b5b0e-6f0a-4f0e-9a53-0d8a3a1c9f01"
					}
				}
			`, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				`"uuid"`,
				"v0 := NamedRef{}",
				`v0.Key = Key(uuid.MustParse("7b0b5b0e-6f0a-4f0e-9a53-0d8a3a1c9f01"))`,
				"t.Style.Variant = v0",
			)
		})

		It("Should parse the default of a uuid field", func() {
			resp := MustGenerate(`
				@go output "core/pkg/service/x"

				Holder struct {
					id uuid = "7b0b5b0e-6f0a-4f0e-9a53-0d8a3a1c9f01"
				}
			`, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				`h.ID = uuid.MustParse("7b0b5b0e-6f0a-4f0e-9a53-0d8a3a1c9f01")`,
			)
		})

		It("Should fill a union literal nested in a variant", func() {
			nested := `
				@go output "core/pkg/service/x"

				Window union on variant {
					dynamic {
						span int64 = 0
					}
					static {
						start int64 = 0
					}
				}

				Ref union on variant {
					key {
						key string
					}
					window {
						key    string
						window Window
					}
				}

				Log struct {
					range Ref = {
						variant = "window",
						key = "r7",
						window = { variant = "dynamic", span = 7 }
					}
				}
			`
			resp := MustGenerate(nested, "x", loader, goPlugin)
			content := MustContentOf(resp, "types.gen.go")
			ExpectContent(resp, "types.gen.go").ToContain(
				"v0 := WindowRef{}",
				`v0.Key = "r7"`,
				"v1 := DynamicWindow{}",
				"v1.Span = 7",
				"v0.Window.Variant = v1",
				"l.Range.Variant = v0",
			)
			Expect(strings.Index(content, "v0.Window.Variant = v1")).
				To(BeNumerically("<", strings.Index(content, "l.Range.Variant = v0")))
		})

		It(
			"Should allocate optional fields a union literal sets",
			func() {
				optional := `
				@go output "core/pkg/service/x"

				Meta struct { name string }

				Ref union on variant {
					key {
						key string
					}
					window {
						label string?
						span  int64?
						meta  Meta?
					}
				}

				Log struct {
					range Ref = {
						variant = "window",
						label = "x",
						span = 7,
						meta = { name = "m" }
					}
				}
			`
				resp := MustGenerate(optional, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"v0 := WindowRef{}",
					`v0.Label = new(string("x"))`,
					"v0.Span = new(int64(7))",
					"v0.Meta = &Meta{}",
					`v0.Meta.Name = "m"`,
					"l.Range.Variant = v0",
				)
			},
		)

		It(
			"Should set the defaults of the structs a literal default builds",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Tab struct {
					name string
					size int64 = 5
				}

				Node union on variant {
					leaf {
						meta Tab?
					}
					split {
						size int64
					}
				}

				Panel struct {
					root Node  = { variant = "leaf", meta = { name = "m" } }
					tabs Tab[] = [{ name = "a" }]
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"v0.Meta = &Tab{}\n\t\tv0.Meta.SetDefaults()\n"+
						"\t\tv0.Meta.Name = \"m\"",
					"v0 := Tab{}\n\t\tv0.SetDefaults()\n\t\tv0.Name = \"a\"",
				)
			},
		)

		It(
			"Should fill the default groups of the structs a literal default builds",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Bounds struct {
					lower float64  = 0 { @default group "range" }
					upper float64  = 1 { @default group "range" }
					tags  string[] = ["t"]
				}

				Node union on variant {
					leaf {
						bounds Bounds?
					}
					split {
						size int64
					}
				}

				Panel struct {
					root   Node     = { variant = "leaf", bounds = { lower = 2 } }
					bounds Bounds[] = [{ upper = 3, tags = [] }]
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"v0.Bounds = &Bounds{}\n"+
						"\t\tv0.Bounds.SetUngroupedDefaults()\n"+
						"\t\tv0.Bounds.Lower = 2\n"+
						"\t\tv0.Bounds.DefaultGroups()\n",
					"v0 := Bounds{}\n"+
						"\t\tv0.SetUngroupedDefaults()\n"+
						"\t\tv0.Upper = 3\n"+
						"\t\tv0.Tags = nil\n"+
						"\t\tv0.DefaultGroups()\n",
				)
			},
		)

		It(
			"Should build object array elements of a union literal",
			func() {
				objects := `
				@go output "core/pkg/service/x"

				Tab struct { name string }

				Node union on variant {
					leaf {
						tabs Tab[]
					}
					split {
						size int64
					}
				}

				Panel struct {
					root Node = { variant = "leaf", tabs = [{ name = "first" }] }
				}
			`
				resp := MustGenerate(objects, "x", loader, goPlugin)
				content := MustContentOf(resp, "types.gen.go")
				ExpectContent(resp, "types.gen.go").ToContain(
					"v0 := LeafNode{}",
					"v1 := Tab{}",
					`v1.Name = "first"`,
					"v0.Tabs = []Tab{v1}",
					"p.Root.Variant = v0",
				)
				Expect(strings.Index(content, `v1.Name = "first"`)).
					To(BeNumerically("<", strings.Index(content, "v0.Tabs = []Tab{v1}")))
			},
		)

		It(
			"Should fill a union literal inside a struct default",
			func() {
				inStruct := `
				@go output "core/pkg/service/x"

				CJC union on source {
					built_in {}
					const_val {
						val float64 = 0
					}
				}

				Item struct { cjc CJC }

				Cfg struct { item Item = { cjc = { source = "const_val", val = 5 } } }
			`
				resp := MustGenerate(inStruct, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (c *Cfg) SetDefaults() {",
					"v0 := ConstValCJC{}",
					"v0.Val = 5",
					"c.Item.CJC.Variant = v0",
				)
			},
		)
	})
})

var _ = Describe("Default group generation", func() {
	var (
		loader   *MockFileLoader
		goPlugin *types.Plugin
	)
	BeforeEach(func() {
		loader = NewMockFileLoader()
		goPlugin = types.New(types.DefaultOptions())
	})

	It(
		"Should guard each group apart and set ungrouped fields without a guard",
		func() {
			source := `
			@go output "core/pkg/service/x"

			TwoPointLin struct {
				first_electrical  float64 = 0 { @default group "electrical" }
				second_electrical float64 = 1 { @default group "electrical" }
				first_physical    float64 = 0 { @default group "physical" }
				second_physical   float64 = 2 { @default group "physical" }
				label             string  = "signal"
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (t *TwoPointLin) SetDefaults() {\n"+
					"\tt.SetUngroupedDefaults()\n\tt.DefaultGroups()\n}",
				"func (t *TwoPointLin) SetUngroupedDefaults() {\n"+
					"\tt.Label = \"signal\"\n}",
				"func (t *TwoPointLin) DefaultGroups() {\n"+
					"\tif t.FirstElectrical == 0 && t.SecondElectrical == 0 {\n"+
					"\t\tt.SecondElectrical = 1\n\t}\n"+
					"\tif t.FirstPhysical == 0 && t.SecondPhysical == 0 {\n"+
					"\t\tt.SecondPhysical = 2\n\t}\n}",
			)
		},
	)

	It("Should set grouped inline union variant fields", func() {
		source := `
			@go output "core/pkg/service/x"

			Units enum {
				volts = "Volts"
				amps  = "Amps"
			}

			Scale union on type {
				map {
					pre_scaled_min float64 = 0 { @default group "pre_scaled" }
					pre_scaled_max float64 = 1 { @default group "pre_scaled" }
					units          Units   = volts
				}
			}
		`
		resp := MustGenerate(source, "x", loader, goPlugin)
		ExpectContent(resp, "types.gen.go").ToContain(
			"func (m *MapScale) SetUngroupedDefaults() {\n\tm.Units = UnitsVolts\n}",
			"func (m *MapScale) DefaultGroups() {\n"+
				"\tif m.PreScaledMin == 0 && m.PreScaledMax == 0 {\n"+
				"\t\tm.PreScaledMax = 1\n\t}\n}",
		)
	})

	It(
		"Should emit no SetDefaults for a group whose members all default to zero",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Cfg struct {
				lower float64 = 0 { @default group "range" }
				upper float64 = 0 { @default group "range" }
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToNotContain("SetDefaults")
		},
	)
})

var _ = Describe("Decode-time default generation", func() {
	var (
		loader   *MockFileLoader
		goPlugin *types.Plugin
	)
	BeforeEach(func() {
		loader = NewMockFileLoader()
		goPlugin = types.New(types.DefaultOptions())
	})

	It(
		"Should set every default without a zero guard and decode over the defaults",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Cfg struct {
				rolling int32 = 1
				name    string = "untitled"
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				`"encoding/json/jsontext"`,
				`vmsgpack "github.com/vmihailenco/msgpack/v5"`,
				"func (c *Cfg) SetDefaults() {\n\tc.Rolling = 1\n"+
					"\tc.Name = \"untitled\"\n}",
				"func (c *Cfg) UnmarshalJSONFrom(dec *jsontext.Decoder) error {\n"+
					"\ttype plain Cfg\n"+
					"\tif reflect.ValueOf(*c).IsZero() {\n\t\tc.SetDefaults()\n\t}\n"+
					"\treturn json.UnmarshalDecode(dec, (*plain)(c))\n}",
				"func (c *Cfg) DecodeMsgpack(dec *vmsgpack.Decoder) error {\n"+
					"\ttype plain Cfg\n"+
					"\tif reflect.ValueOf(*c).IsZero() {\n\t\tc.SetDefaults()\n\t}\n"+
					"\treturn dec.Decode((*plain)(c))\n}",
			)
		},
	)

	It(
		"Should set only the non-zero leaves of a struct default",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Bounds struct {
				lower float64
				upper float64
			}

			Cfg struct {
				bounds Bounds = { lower = 0, upper = 100 }
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToContain("func (c *Cfg) SetDefaults() {\n\tc.Bounds.Upper = 100\n}").
				ToNotContain("func (b *Bounds) SetDefaults()", "c.Bounds.Lower =")
		},
	)

	It(
		"Should set the defaults of a required nested struct but not of an optional, "+
			"slice, or map one",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Inner struct { rolling int32 = 1 }
			Outer struct {
				inner  Inner
				maybe  Inner?
				list   Inner[]
				byName map<string, Inner>
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToContain(
					"func (o *Outer) SetDefaults() {\n\to.Inner.SetDefaults()\n}",
					"func (i *Inner) UnmarshalJSONFrom(",
					"func (o *Outer) UnmarshalJSONFrom(",
				).
				ToNotContain(
					"o.Maybe.SetDefaults()",
					"o.List[i].SetDefaults()",
					"value.SetDefaults()",
				)
		},
	)

	It(
		"Should emit no SetDefaults on a struct that reaches defaults only in a slice",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Inner struct { rolling int32 = 1 }
			Outer struct { list Inner[] }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToContain("func (i *Inner) SetDefaults() {").
				ToNotContain(
					"func (o *Outer) SetDefaults()",
					"func (o *Outer) UnmarshalJSONFrom(",
				)
		},
	)

	It(
		"Should give an embedded parent no decode hooks and set its defaults from the "+
			"embedder",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Base struct { rate float64 = 0.2 }
			Cfg struct extends Base { mode string = "auto" }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToContain(
					"func (b *Base) SetDefaults() {\n\tb.Rate = 0.2\n}",
					"func (c *Cfg) SetDefaults() {\n\tc.Base.SetDefaults()\n"+
						"\tc.Mode = \"auto\"\n}",
					"func (c *Cfg) UnmarshalJSONFrom(",
				).
				ToNotContain(
					"func (b *Base) UnmarshalJSONFrom(",
					"func (b *Base) DecodeMsgpack(",
				)
		},
	)

	DescribeTable(
		"Should reject an embedded type with defaults that a field holds",
		func(field string) {
			source := `
			@go output "core/pkg/service/x"

			Base struct { rate float64 = 0.2 }
			Cfg struct extends Base { mode string = "auto" }
			Bases = Base[]
			BaseMap = map<string, Base>
			DistinctBases Base[]
			Page struct<T> { items T[] }
			Box struct<T> { item T }
			Name struct { value string }
			Pair struct<A, B> { a A b B }
			Outer struct { ` + field + ` }
		`
			table, diag := Analyze(source, "x", loader)
			Expect(diag).To(HaveNoDiagnostics())
			req := &plugin.Request{Resolutions: table}
			Expect(goPlugin.Generate(req)).Error().To(MatchError(ContainSubstring(
				"Outer.items: Base has defaults and another struct embeds it, so it " +
					"cannot be held in a slice, a map, an optional field, or a " +
					"generic struct",
			)))
		},
		Entry("in a slice", "items Base[]"),
		Entry("in a map value", "items map<string, Base>"),
		Entry("in an optional field", "items Base?"),
		Entry("in a named slice", "items Bases"),
		Entry("in a named map", "items BaseMap"),
		Entry("in a distinct slice", "items DistinctBases"),
		Entry("in a slice of a generic struct", "items Page<Base>"),
		Entry("in a type parameter field of a generic struct", "items Box<Base>"),
		Entry("in a generic struct inside a slice", "items Box<Base>[]"),
		Entry(
			"in a second instantiation of a generic struct",
			"items Pair<Box<Name>, Box<Base>>",
		),
	)

	It(
		"Should reject an embedded type with defaults that a generic struct extends",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Base struct { rate float64 = 0.2 }
			Page struct<T> extends Base { items T[] }
		`
			table, diag := Analyze(source, "x", loader)
			Expect(diag).To(HaveNoDiagnostics())
			req := &plugin.Request{Resolutions: table}
			Expect(goPlugin.Generate(req)).Error().To(MatchError(ContainSubstring(
				"Page.Base: Base has defaults and another struct embeds it",
			)))
		},
	)

	It(
		"Should reject a generic struct that instantiates itself without end",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Box struct<T> { item T }
			Node struct<T> { kids Node<Box<T>>[] }
		`
			table, diag := Analyze(source, "x", loader)
			Expect(diag).To(HaveNoDiagnostics())
			req := &plugin.Request{Resolutions: table}
			Expect(goPlugin.Generate(req)).Error().To(MatchError(ContainSubstring(
				"Node.kids: Node instantiates itself without end",
			)))
		},
	)

	It(
		"Should accept a generic struct that recurses into a fixed instantiation",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Base struct { rate float64 = 0.2 }
			Wrapper struct { name string }
			Tree struct<T> {
				value T
				kids  Tree<Wrapper>[]
			}
			Outer struct { t Tree<Base> }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain("T Tree[Base]")
		},
	)

	It(
		"Should accept a generic struct nested in itself",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Base struct { rate float64 = 0.2 }
			Box struct<T> { item T }
			Outer struct { items Box<Box<Base>> }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain("Items Box[Box[Base]]")
		},
	)

	It(
		"Should reject an embedded type with defaults in a required field of a "+
			"generic struct",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Base struct { rate float64 = 0.2 }
			Cfg struct extends Base { mode string = "auto" }
			Page struct<T> { meta Base items T[] }
		`
			table, diag := Analyze(source, "x", loader)
			Expect(diag).To(HaveNoDiagnostics())
			req := &plugin.Request{Resolutions: table}
			Expect(goPlugin.Generate(req)).Error().To(MatchError(ContainSubstring(
				"Page.meta: Base has defaults and another struct embeds it",
			)))
		},
	)

	DescribeTable(
		"Should reject an embedded type with defaults that an inline variant field "+
			"holds",
		func(field string) {
			source := `
			@go output "core/pkg/service/x"

			Base struct { rate float64 = 0.2 }
			Cfg struct extends Base { mode string = "auto" }
			Shape union on type {
				box { ` + field + ` }
				dot {}
			}
		`
			table, diag := Analyze(source, "x", loader)
			Expect(diag).To(HaveNoDiagnostics())
			req := &plugin.Request{Resolutions: table}
			Expect(goPlugin.Generate(req)).Error().To(MatchError(ContainSubstring(
				"BoxShape.items: Base has defaults and another struct embeds it, so " +
					"it cannot be held in a slice, a map, an optional field, or a " +
					"generic struct",
			)))
		},
		Entry("in a slice", "items Base[]"),
		Entry("in a map value", "items map<string, Base>"),
		Entry("in an optional field", "items Base?"),
	)

	It(
		"Should accept an embedded type without defaults that a field holds",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Base struct { name string }
			Cfg struct extends Base { mode string = "auto" }
			Outer struct { items Base[] }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain("Items []Base")
		},
	)

	It(
		"Should accept an embedded type with defaults in a required field",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Base struct { rate float64 = 0.2 }
			Cfg struct extends Base { mode string = "auto" }
			Outer struct { item Base }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToContain("func (o *Outer) SetDefaults() {\n\to.Item.SetDefaults()\n}")
		},
	)

	It(
		"Should give decode hooks to a @create struct, whose New Go omits",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Doc struct {
				name string = "untitled"

				@create
			}
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToContain("func (d *Doc) UnmarshalJSONFrom(").
				ToNotContain("type New ")
		},
	)

	Describe("Default groups", func() {
		It(
			"Should set a group only when every member is zero",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Cfg struct {
					lower float64 = 0 { @default group "range" }
					upper float64 = 1 { @default group "range" }
					name  string  = "untitled"
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (c *Cfg) SetDefaults() {\n\tc.SetUngroupedDefaults()\n"+
						"\tc.DefaultGroups()\n}",
					"func (c *Cfg) SetUngroupedDefaults() {\n\tc.Name = \"untitled\"\n}",
					"func (c *Cfg) DefaultGroups() {\n"+
						"\tif c.Lower == 0 && c.Upper == 0 {\n\t\tc.Upper = 1\n\t}\n}",
				)
			},
		)

		It("Should document the group rule on every grouped method", func() {
			source := `
				@go output "core/pkg/service/x"

				Cfg struct {
					lower float64 = 0 { @default group "range" }
					upper float64 = 1 { @default group "range" }
				}
			`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"// SetDefaults sets every field outside a default group to its "+
					"schema default. Each\n// default group takes its defaults only "+
					"when all of its members are zero.\nfunc (c *Cfg) SetDefaults() {",
				"// DefaultGroups sets the defaults of each default group whose "+
					"members are all zero, in\n// this type and in the types it "+
					"embeds or holds. A group with a non-zero member keeps\n// its "+
					"values.\nfunc (c *Cfg) DefaultGroups() {",
			)
		})

		It(
			"Should set the groups of a decoded value only when it started zero",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Cfg struct {
					lower float64 = 0 { @default group "range" }
					upper float64 = 1 { @default group "range" }
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"// UnmarshalJSONFrom decodes the input over the value. A zero value "+
						"first takes its\n// defaults outside its default groups.",
					"// DecodeMsgpack decodes the input over the value, as "+
						"UnmarshalJSONFrom does.",
					"\tfresh := reflect.ValueOf(*c).IsZero()\n\tif fresh {\n"+
						"\t\tc.SetUngroupedDefaults()\n\t}\n"+
						"\tif err := json.UnmarshalDecode(dec, (*plain)(c)); err != nil {"+
						"\n\t\treturn err\n\t}\n"+
						"\tif fresh {\n\t\tc.DefaultGroups()\n\t}"+
						"\n\treturn nil\n}",
					"\tfresh := reflect.ValueOf(*c).IsZero()\n\tif fresh {\n"+
						"\t\tc.SetUngroupedDefaults()\n\t}\n"+
						"\tif err := dec.Decode((*plain)(c)); err != nil {"+
						"\n\t\treturn err\n\t}\n"+
						"\tif fresh {\n\t\tc.DefaultGroups()\n\t}"+
						"\n\treturn nil\n}",
				)
			},
		)

		It(
			"Should set a nested field's groups from the parent that prefilled it",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Range struct {
					lower float64 = 0 { @default group "range" }
					upper float64 = 1 { @default group "range" }
					units string  = "volts"
				}

				Cfg struct { range Range }
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (c *Cfg) SetUngroupedDefaults() {\n"+
						"\tc.Range.SetUngroupedDefaults()\n}",
					"func (c *Cfg) DefaultGroups() {\n\tc.Range.DefaultGroups()\n}",
					"func (r *Range) UnmarshalJSONFrom(",
				)
			},
		)

		It(
			"Should set a child's restated group before its embedded parent's",
			func() {
				source := `
				@go output "core/pkg/service/x"

				MinMax struct {
					min_val float64 = 0 { @default group "range" }
					max_val float64 = 1 { @default group "range" }
				}

				Cfg struct extends MinMax {
					min_val = 2 { @default group "range" }
					max_val = 100 { @default group "range" }
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"func (c *Cfg) SetUngroupedDefaults() {\n"+
						"\tc.MinMax.SetUngroupedDefaults()\n}",
					"func (c *Cfg) DefaultGroups() {\n"+
						"\tif c.MinVal == 0 && c.MaxVal == 0 {\n"+
						"\t\tc.MinVal = 2\n\t\tc.MaxVal = 100\n\t}\n"+
						"\tc.MinMax.DefaultGroups()\n}",
				)
			},
		)

		It(
			"Should decode a grouped union variant over its ungrouped defaults",
			func() {
				source := `
				@go output "core/pkg/service/x"

				Scale union on type {
					map {
						pre_scaled_min float64 = 0 { @default group "pre_scaled" }
						pre_scaled_max float64 = 1 { @default group "pre_scaled" }
					}
					none {}
				}
			`
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"\t\tv.MapScale.SetUngroupedDefaults()\n" +
						"\t\tif err := json.Unmarshal(data, &v, opts); err != nil {\n" +
						"\t\t\treturn err\n\t\t}\n\t\tv.MapScale.DefaultGroups()\n",
				)
			},
		)
	})

	It(
		"Should scope the setup of a union literal default in its own block",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Leaf struct {}
			Split struct { size int32 }
			Node union on variant {
				leaf  Leaf
				split Split
			}
			Panel struct { root Node = leaf }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (p *Panel) SetDefaults() {\n\tp.Root.Variant = LeafNode{}\n}",
			)
		},
	)

	It(
		"Should set the defaults of a defaulted union variant in its own block",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Leaf struct { depth int32 = 3 }
			Split struct { size int32 }
			Node union on variant {
				leaf  Leaf
				split Split
			}
			Panel struct { root Node = leaf }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (p *Panel) SetDefaults() {\n\t{\n\t\tv0 := LeafNode{}\n" +
					"\t\tv0.SetDefaults()\n\t\tp.Root.Variant = v0\n\t}\n}",
			)
		},
	)

	It(
		"Should write a zero default that overrides an inherited default",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Parent struct { rate float64 = 0.2 }
			Child struct extends Parent { rate float64 = 0 }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToContain(
					"func (c *Child) SetDefaults() {\n\tc.Parent.SetDefaults()\n" +
						"\tc.Rate = 0\n}",
				).
				ToNotContain("c.Rate == 0")
		},
	)

	It(
		"Should build a struct default that overrides an inherited one in full",
		func() {
			source := `
			@go output "core/pkg/service/x"

			XY struct {
				x int32
				y int32
			}
			Parent struct { pos XY = { x = 5, y = 0 } }
			Child struct extends Parent { pos XY = { x = 0, y = 3 } }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (c *Child) SetDefaults() {\n\tc.Parent.SetDefaults()\n\t{\n" +
					"\t\tv0 := XY{}\n\t\tv0.X = 0\n\t\tv0.Y = 3\n\t\tc.Pos = v0\n\t}\n}",
			)
		},
	)

	It(
		"Should set a restated literal's groups after the decode",
		func() {
			source := `
			@go output "core/pkg/service/x"

			MinMax struct {
				min_val float64 = 0 { @default group "range" }
				max_val float64 = 1 { @default group "range" }
				label   string  = "signal"
			}
			Parent struct { range MinMax = {} }
			Child struct extends Parent { range MinMax = { min_val = -10 } }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToContain(
					"\t\tv0 := MinMax{}\n\t\tv0.SetUngroupedDefaults()\n"+
						"\t\tv0.MinVal = -10\n\t\tc.Range = v0\n",
					"func (c *Child) DefaultGroups() {\n\tc.Parent.DefaultGroups()\n"+
						"\tc.Range.DefaultGroups()\n}",
				).
				ToNotContain("v0.DefaultGroups()")
		},
	)

	It(
		"Should set a union literal's groups after its members",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Scale union on type {
				map {
					min_val float64 = 0 { @default group "range" }
					max_val float64 = 1 { @default group "range" }
				}
				none {}
			}
			Cfg struct { scale Scale = { type = "map", min_val = -10 } }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"v0 := MapScale{}\n\t\tv0.SetUngroupedDefaults()\n" +
					"\t\tv0.MinVal = -10\n\t\tv0.DefaultGroups()\n",
			)
		},
	)

	It(
		"Should clear a list that an enclosing default filled",
		func() {
			source := `
			@go output "core/pkg/service/x"

			A struct { items int32[] }
			T struct { a A = { items = [1] } }
			Parent struct { t T = {} }
			Child struct extends Parent { t T = { a = { items = [] } } }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"\t\tv0 := T{}\n\t\tv0.SetDefaults()\n\t\tv0.A.Items = nil\n" +
					"\t\tc.T = v0\n",
			)
		},
	)

	It(
		"Should set the defaults of a required field typed by an alias",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Inner struct { rate int32 = 5 }
			Alias = Inner
			Outer struct { child Alias }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToContain("func (o *Outer) SetDefaults() {\n\to.Child.SetDefaults()\n}")
		},
	)

	It(
		"Should set the defaults of a parent named through an alias",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Base struct { rate int32 = 10 }
			Alias = Base
			Child struct extends Alias { mode string = "auto" }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"func (c *Child) SetDefaults() {\n\tc.Alias.SetDefaults()\n" +
					"\tc.Mode = \"auto\"\n}",
			)
		},
	)

	It(
		"Should write a zero leaf that overrides a nested type's own default",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Inner struct {
				rate int32 = 5
				tags string[] = ["a"]
			}
			Outer struct { inner Inner = { rate = 0, tags = [] } }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").
				ToContain(
					"func (o *Outer) SetDefaults() {\n\to.Inner.SetDefaults()\n"+
						"\to.Inner.Rate = 0\n\to.Inner.Tags = nil\n}",
				).
				ToNotContain("o.Inner.Rate == 0", "o.Inner.Tags == nil")
		},
	)

	It(
		"Should set a union base's defaults on a defaulted variant",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Base struct { weight int32 = 2 }
			Leaf struct { name string? }
			Split struct { size int32 }
			Node union on variant extends Base {
				leaf  Leaf
				split Split
			}
			Panel struct { root Node = leaf }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"v0 := LeafNode{}\n\t\tv0.SetDefaults()\n",
			)
		},
	)

	It(
		"Should clear a variant's default list that a union literal sets empty",
		func() {
			source := `
			@go output "core/pkg/service/x"

			Leaf struct { values int32[] = [1] }
			Split struct { size int32 }
			Node union on variant {
				leaf  Leaf
				split Split
			}
			Panel struct { root Node = { variant = "leaf", values = [] } }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "types.gen.go").ToContain(
				"v0.SetDefaults()\n\t\tv0.Values = nil\n",
			)
		},
	)

	It(
		"Should give no decode hooks to a parent that another package embeds",
		func() {
			loader.Add("schemas/task", `
			@go output "core/pkg/service/task"

			ReadConfig struct { sample_rate float64 = 10 }
		`)
			source := `
			import "schemas/task"

			@go output "core/pkg/service/ni"

			Cfg struct extends task.ReadConfig { mode string = "auto" }
		`
			resp := MustGenerate(source, "ni", loader, goPlugin)
			ExpectContent(resp, "task/types.gen.go").
				ToContain("func (r *ReadConfig) SetDefaults()").
				ToNotContain(
					"func (r *ReadConfig) UnmarshalJSONFrom(",
					"func (r *ReadConfig) DecodeMsgpack(",
				)
		},
	)

	It(
		"Should give no decode hooks to a type whose versioned copy is embedded",
		func() {
			loader.Add("schemas/xv1", `
			@go output "core/pkg/service/x/versions/v1"

			Base struct { rate float64 = 0.2 }
			Cfg struct extends Base { mode string = "auto" }
		`)
			source := `
			import "schemas/xv1"

			@go output "core/pkg/service/x"

			Base struct { rate float64 = 0.2 }
			Doc struct { cfg xv1.Cfg }
		`
			resp := MustGenerate(source, "x", loader, goPlugin)
			ExpectContent(resp, "service/x/types.gen.go").
				ToContain(
					"func (b *Base) SetDefaults()",
					"func (d *Doc) UnmarshalJSONFrom(",
				).
				ToNotContain("func (b *Base) UnmarshalJSONFrom(")
		},
	)

	Describe("Union variants", func() {
		const source = `
			@go output "core/pkg/service/x"

			LinearParams struct { slope int32 = 1 }
			NoneParams struct {}

			Scale union on type {
				linear LinearParams
				none   NoneParams
			}
		`

		It(
			"Should give a variant SetDefaults but no decode hooks",
			func() {
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").
					ToContain(
						"func (l *LinearScale) SetDefaults() {\n"+
							"\tl.LinearParams.SetDefaults()\n}",
						"func (l *LinearParams) SetDefaults() {\n\tl.Slope = 1\n}",
					).
					ToNotContain(
						"func (l *LinearScale) UnmarshalJSONFrom(",
						"func (l *LinearParams) UnmarshalJSONFrom(",
						"func (n *NoneScale) SetDefaults()",
					)
			},
		)

		It(
			"Should decode a variant over its defaults",
			func() {
				resp := MustGenerate(source, "x", loader, goPlugin)
				ExpectContent(resp, "types.gen.go").ToContain(
					"\t\t\tLinearScale\n\t\t}\n\t\tv.LinearScale.SetDefaults()\n"+
						"\t\tif err := json.Unmarshal(data, &v, opts); err != nil {",
					"\t\t\tNoneScale\n\t\t}\n"+
						"\t\tif err := json.Unmarshal(data, &v, opts); err != nil {",
				)
			},
		)
	})
})
