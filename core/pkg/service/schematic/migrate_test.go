// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package schematic_test

import (
	"embed"
	"encoding/hex"
	"maps"
	"slices"
	"strconv"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	gorptestutil "github.com/synnaxlabs/gorp/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	servicecolor "github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	symbolversions "github.com/synnaxlabs/synnax/pkg/service/schematic/symbol/versions"
	symbolv0 "github.com/synnaxlabs/synnax/pkg/service/schematic/symbol/versions/v0"
	symbolv3 "github.com/synnaxlabs/synnax/pkg/service/schematic/symbol/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/schematic/symbol/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/versions"
	v11 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v11"
	v13 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v13"
	v14 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v14"
	"github.com/synnaxlabs/synnax/pkg/service/vis"
	"github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/types"
)

//go:embed testdata/released/v0.61.4/*.hex testdata/released/v0.62.0/*.hex
//go:embed testdata/released/v0.62.2/*.hex
var released embed.FS

// openStore returns a DB on kvDB that holds the schematic migrations through
// schematicLast and the symbol migrations through symbolLast as applied. An empty key
// applies none.
func openStore(ctx SpecContext, kvDB kv.DB, schematicLast, symbolLast string) *gorp.DB {
	GinkgoHelper()
	db := DeferClose(gorp.Wrap(kvDB))
	StartRun(db.Run)
	apply := func(namespace string, chain []gorp.Migration, last string) {
		GinkgoHelper()
		if last == "" {
			return
		}
		i := slices.IndexFunc(chain, func(m gorp.Migration) bool {
			return m.Key() == last
		})
		Expect(i).ToNot(Equal(-1))
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  namespace,
			Migrations: chain[:i+1],
		})).To(Succeed())
	}
	apply(
		types.Name[schematic.Schematic](),
		versions.NewMigrations(versions.MigrationsConfig{}),
		schematicLast,
	)
	apply(
		types.Name[symbol.Symbol](),
		symbolversions.NewMigrations(symbolversions.MigrationsConfig{}),
		symbolLast,
	)
	return db
}

// openShipped returns a DB that holds the migrations that core/v0.62.0 ran.
func openShipped(ctx SpecContext) *gorp.DB {
	GinkgoHelper()
	return openStore(
		ctx,
		memkv.New(),
		v13.NameMigration.Key(),
		v4.NameMigration.Key(),
	)
}

// retrieveSchematic returns the stored schematic with key.
func retrieveSchematic(
	ctx SpecContext,
	db *gorp.DB,
	key schematic.Key,
) schematic.Schematic {
	GinkgoHelper()
	var sc schematic.Schematic
	Expect(gorp.BindValue(gorp.NewRetrieve[schematic.Key, *schematic.Schematic]().
		Where(gorp.MatchKeys[schematic.Key, *schematic.Schematic](key)), &sc).
		Exec(ctx, db)).To(Succeed())
	return sc
}

// openService opens the schematic service on db, which runs its migrations.
func openService(ctx SpecContext, db *gorp.DB) *schematic.Service {
	GinkgoHelper()
	enums := MustOpen(enumeration.OpenService(ctx, enumeration.ServiceConfig{DB: db}))
	groups := MustOpen(
		group.OpenService(
			ctx,
			group.ServiceConfig{DB: db, NameRules: channeltestutil.NameRules()},
		),
	)
	return MustOpen(schematic.OpenService(ctx, schematic.ServiceConfig{
		DB:          db,
		Group:       groups,
		ImEx:        imex.NewService(),
		Channel:     channelSvc,
		Enumeration: enums,
	}))
}

// decodeReleased decodes the record that core/v0.62.0 stored in the named file.
func decodeReleased[T any](name string) T {
	GinkgoHelper()
	return decodeRecord[T]("v0.62.0", name)
}

// decodeRecord decodes the record that the Core of release stored in the named file.
func decodeRecord[T any](release, name string) T {
	GinkgoHelper()
	raw := MustSucceed(released.ReadFile("testdata/released/" + release + "/" + name))
	b := MustSucceed(hex.DecodeString(strings.ReplaceAll(string(raw), "\n", "")))
	var v T
	Expect(orc.Codec.Decode(b, &v)).To(Succeed())
	return v
}

var _ = Describe("Stored v4 symbols", func() {
	It("Should give the commands of an actuator to each symbol that a custom_actuator "+
		"node draws", func(ctx SpecContext) {
		db := openShipped(ctx)
		spec := v4.Spec{
			SVG:     `<svg><rect id="b"/></svg>`,
			Variant: "static",
			Scale:   1,
			States:  []v4.State{{Key: "off", Name: "Off"}, {Key: "on", Name: "On"}},
		}
		drawn := v4.Symbol{Key: uuid.New(), Name: "Drawn", Data: spec}
		static := v4.Symbol{Key: uuid.New(), Name: "Static", Data: spec}
		Expect(gorp.NewCreate[v4.Key, *v4.Symbol]().
			Entries(&[]*v4.Symbol{&drawn, &static}).
			Exec(ctx, db)).To(Succeed())
		node := func(key string, v v13.NodeConfigVariant) v13.Node {
			return v13.Node{Key: key, Config: v13.NodeConfig{Variant: v}}
		}
		sc := v13.Schematic{
			Key:  uuid.New(),
			Name: "Schematic",
			Nodes: []v13.Node{
				node("a", v13.CustomActuatorNodeConfig{SpecKey: drawn.Key.String()}),
				node("b", v13.CustomStaticNodeConfig{SpecKey: static.Key.String()}),
				node("c", v13.CustomActuatorNodeConfig{SpecKey: "not-a-uuid"}),
			},
		}
		Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().
			Entry(&sc).
			Exec(ctx, db)).To(Succeed())
		openService(ctx, db)
		retrieve := func(key symbol.Key) symbol.Symbol {
			GinkgoHelper()
			var sym symbol.Symbol
			Expect(gorp.BindValue(gorp.NewRetrieve[symbol.Key, *symbol.Symbol]().
				Where(gorp.MatchKeys[symbol.Key, *symbol.Symbol](key)), &sym).
				Exec(ctx, db)).To(Succeed())
			return sym
		}
		Expect(retrieve(drawn.Key).Data.Commands).To(HaveLen(2))
		Expect(retrieve(static.Key).Data.Commands).To(BeEmpty())
	})

	It("Should keep the value 1 looks of a static symbol that a custom_actuator node "+
		"draws, and drop them from one that no node draws", func(ctx SpecContext) {
		db := openShipped(ctx)
		red, green := color.Color{R: 255, A: 255}, color.Color{G: 255, A: 255}
		black, white := color.Color{A: 255}, color.Color{R: 255, G: 255, B: 255, A: 255}
		region := func(fill, stroke color.Color) []v4.Region {
			return []v4.Region{{
				Key:         "b",
				Name:        "b",
				Selectors:   []string{"#b"},
				FillColor:   &fill,
				StrokeColor: &stroke,
			}}
		}
		spec := v4.Spec{
			SVG:     `<svg><rect id="b"/></svg>`,
			Variant: "static",
			Scale:   1,
			States: []v4.State{
				{Key: "off", Name: "Off", Regions: region(red, black)},
				{Key: "on", Name: "On", Regions: region(green, white)},
			},
		}
		drawn := v4.Symbol{Key: uuid.New(), Name: "Drawn", Data: spec}
		plain := v4.Symbol{Key: uuid.New(), Name: "Plain", Data: spec}
		Expect(gorp.NewCreate[v4.Key, *v4.Symbol]().
			Entries(&[]*v4.Symbol{&drawn, &plain}).
			Exec(ctx, db)).To(Succeed())
		sc := v13.Schematic{
			Key:  uuid.New(),
			Name: "Schematic",
			Nodes: []v13.Node{{Key: "a", Config: v13.NodeConfig{
				Variant: v13.CustomActuatorNodeConfig{SpecKey: drawn.Key.String()},
			}}},
		}
		Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().Entry(&sc).Exec(ctx, db)).
			To(Succeed())
		openService(ctx, db)
		looks := func(key symbol.Key) []symbol.Look {
			GinkgoHelper()
			var sym symbol.Symbol
			Expect(gorp.BindValue(gorp.NewRetrieve[symbol.Key, *symbol.Symbol]().
				Where(gorp.MatchKeys[symbol.Key, *symbol.Symbol](key)), &sym).
				Exec(ctx, db)).To(Succeed())
			return sym.Data.Looks
		}
		when := func(values ...float64) *symbol.Condition {
			return &symbol.Condition{
				Variant: symbol.EqualsCondition{State: "active", Values: values},
			}
		}
		fill := func(c color.Color) *symbol.Paint {
			return &symbol.Paint{Variant: symbol.ColorPaint{
				Value: servicecolor.Ref{Variant: servicecolor.FixedRef{Value: c}},
			}}
		}
		entry := &symbol.Paint{Variant: symbol.EntryPaint{State: "active"}}
		Expect(looks(drawn.Key)).To(Equal([]symbol.Look{
			{Key: "entry-b-stroke", Part: new("b"), When: when(0, 1), Stroke: entry},
			{Key: "look-1", Part: new("b"), When: when(0), Fill: fill(red)},
			{Key: "look-2", Part: new("b"), When: when(1), Fill: fill(green)},
		}))
		Expect(looks(plain.Key)).To(Equal([]symbol.Look{
			{Key: "entry-b-stroke", Part: new("b"), Stroke: entry},
			{Key: "look-1", Part: new("b"), Fill: fill(red)},
		}))
	})

	Describe("A symbol with one state that a custom_actuator node draws", func() {
		var db *gorp.DB
		BeforeEach(func(ctx SpecContext) { db = openShipped(ctx) })
		// store stores a static v4 symbol named name with the one state Base.
		store := func(ctx SpecContext, name string) v4.Symbol {
			GinkgoHelper()
			blue := color.Color{R: 40, G: 80, B: 220, A: 255}
			sym := v4.Symbol{Key: uuid.New(), Name: name, Data: v4.Spec{
				SVG:     `<svg><rect class="body"/></svg>`,
				Variant: "static",
				Scale:   1,
				States: []v4.State{{Key: "base", Name: "Base", Regions: []v4.Region{{
					Key:       "body",
					Name:      "Body",
					Selectors: []string{".body"},
					FillColor: &blue,
				}}}},
			}}
			Expect(gorp.NewCreate[v4.Key, *v4.Symbol]().Entry(&sym).Exec(ctx, db)).
				To(Succeed())
			return sym
		}
		// upgrade stores a schematic with a custom_actuator node that draws drawn, then
		// opens the service.
		upgrade := func(ctx SpecContext, drawn v4.Symbol) {
			GinkgoHelper()
			sc := v13.Schematic{
				Key:  uuid.New(),
				Name: "Schematic",
				Nodes: []v13.Node{{Key: "a", Config: v13.NodeConfig{
					Variant: v13.CustomActuatorNodeConfig{SpecKey: drawn.Key.String()},
				}}},
			}
			Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().Entry(&sc).Exec(ctx, db)).
				To(Succeed())
			openService(ctx, db)
		}
		retrieve := func(ctx SpecContext, key symbol.Key) symbol.Symbol {
			GinkgoHelper()
			var sym symbol.Symbol
			Expect(gorp.BindValue(gorp.NewRetrieve[symbol.Key, *symbol.Symbol]().
				Where(gorp.MatchKeys[symbol.Key, *symbol.Symbol](key)), &sym).
				Exec(ctx, db)).To(Succeed())
			return sym
		}
		enumerationOf := func(
			ctx SpecContext,
			sym symbol.Symbol,
		) enumeration.Enumeration {
			GinkgoHelper()
			state := as[symbol.EnumerationState](sym.Data.States[0].Variant)
			var e enumeration.Enumeration
			Expect(
				gorp.BindValue(gorp.NewRetrieve[enumeration.Key, *enumeration.Enumeration]().
					Where(gorp.MatchKeys[enumeration.Key, *enumeration.Enumeration](
						*state.Enumeration,
					)), &e).
					Exec(ctx, db),
			).To(Succeed())
			return e
		}
		base := enumeration.Entry{Key: "base", Value: 0, Name: "Base"}
		on := enumeration.Entry{Key: "on", Value: 1, Name: "On"}

		It("Should make it an actuator that draws value 1 as value 0, with the entry "+
			"On in its own enumeration", func(ctx SpecContext) {
			tank := store(ctx, "Tank")
			upgrade(ctx, tank)
			sym := retrieve(ctx, tank.Key)
			Expect(sym.Data.Looks).To(HaveLen(1))
			Expect(sym.Data.Looks[0].When).To(Equal(&symbol.Condition{
				Variant: symbol.EqualsCondition{
					State:  "active",
					Values: []float64{0, 1},
				},
			}))
			Expect(
				enumerationOf(ctx, sym).Entries,
			).To(Equal([]enumeration.Entry{base, on}))
			var named []enumeration.Enumeration
			Expect(
				gorp.BindValues(gorp.NewRetrieve[enumeration.Key, *enumeration.Enumeration]().
					Where(gorp.Match(func(
						_ gorp.Context,
						e *enumeration.Enumeration,
					) (bool, error) {
						return e.Name == "Tank", nil
					})), &named).
					Exec(ctx, db),
			).To(Succeed())
			Expect(named).To(HaveLen(1))
		})

		It("Should give it a new enumeration with the entry On when another symbol "+
			"links its enumeration", func(ctx SpecContext) {
			tank, twin := store(ctx, "Tank"), store(ctx, "Twin")
			upgrade(ctx, tank)
			drawn, other := retrieve(ctx, tank.Key), retrieve(ctx, twin.Key)
			Expect(enumerationOf(ctx, drawn).Entries).
				To(Equal([]enumeration.Entry{base, on}))
			Expect(
				enumerationOf(ctx, other).Entries,
			).To(Equal([]enumeration.Entry{base}))
		})
	})

	It("Should drop the state binding of a custom_static node whose symbol has no "+
		"states", func(ctx SpecContext) {
		db := openShipped(ctx)
		plain := v4.Symbol{
			Key:  uuid.New(),
			Name: "Plain",
			Data: v4.Spec{SVG: "<svg/>", Variant: "static", Scale: 1},
		}
		Expect(gorp.NewCreate[v4.Key, *v4.Symbol]().Entry(&plain).Exec(ctx, db)).
			To(Succeed())
		sc := v13.Schematic{
			Key:  uuid.New(),
			Name: "Schematic",
			Nodes: []v13.Node{{Key: "a", Config: v13.NodeConfig{
				Variant: v13.CustomStaticNodeConfig{SpecKey: plain.Key.String()},
			}}},
		}
		Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().Entry(&sc).Exec(ctx, db)).
			To(Succeed())
		openService(ctx, db)
		n := retrieveSchematic(ctx, db, sc.Key).Nodes[0]
		cfg, ok := n.Config.Variant.(schematic.SymbolNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(cfg.Spec.Variant).To(Equal(symbol.CustomRef{Key: plain.Key}))
		Expect(cfg.States).To(BeEmpty())
	})
})

var _ = Describe("A store from before v0.54", func() {
	It("Should keep a node on a symbol stored under the pre-v0.54 key format",
		func(ctx SpecContext) {
			kvDB := memkv.New()
			db := openStore(ctx, kvDB, v13.NameMigration.Key(), "")
			sym := symbolv0.Symbol{
				Key:  uuid.New(),
				Name: "Valve",
				Data: msgpack.EncodedJSON{
					"svg":     "<svg/>",
					"variant": "static",
					"scale":   1,
				},
			}
			gorptestutil.SetPreV54Row(ctx, kvDB, "Symbol", sym.Key, sym)
			sc := v13.Schematic{
				Key:  uuid.New(),
				Name: "Schematic",
				Nodes: []v13.Node{{Key: "a", Config: v13.NodeConfig{
					Variant: v13.CustomStaticNodeConfig{SpecKey: sym.Key.String()},
				}}},
			}
			Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().Entry(&sc).Exec(ctx, db)).
				To(Succeed())
			openService(ctx, db)
			n := retrieveSchematic(ctx, db, sc.Key).Nodes[0]
			cfg, ok := n.Config.Variant.(schematic.SymbolNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(cfg.Spec.Variant).To(Equal(symbol.CustomRef{Key: sym.Key}))
		},
	)
})

var _ = Describe("A store from core/v0.61.4", func() {
	It(
		"Should move the overrides of each custom node to records",
		func(ctx SpecContext) {
			db := openStore(
				ctx,
				memkv.New(),
				v11.OwnersMigration.Key(),
				symbolv3.MembersMigration.Key(),
			)
			symbols := []symbolv3.Symbol{
				decodeRecord[symbolv3.Symbol]("v0.61.4", "symbol_vent_valve.hex"),
				decodeRecord[symbolv3.Symbol]("v0.61.4", "symbol_tank.hex"),
				decodeRecord[symbolv3.Symbol]("v0.61.4", "symbol_plain.hex"),
			}
			vent, tank, plain := symbols[0], symbols[1], symbols[2]
			Expect(gorp.NewCreate[symbolv3.Key, *symbolv3.Symbol]().
				Entries(new(lo.ToSlicePtr(symbols))).
				Exec(ctx, db)).To(Succeed())
			stored := decodeRecord[v11.Schematic]("v0.61.4", "custom_nodes.hex")
			Expect(
				gorp.NewCreate[v11.Key, *v11.Schematic]().Entry(&stored).Exec(ctx, db),
			).
				To(Succeed())
			openService(ctx, db)
			nodes := map[string]schematic.SymbolNodeConfig{}
			for _, n := range retrieveSchematic(ctx, db, stored.Key).Nodes {
				cfg, ok := n.Config.Variant.(schematic.SymbolNodeConfig)
				Expect(ok).To(BeTrue())
				nodes[n.Name] = cfg
			}
			fixedRef := func(c color.Color) *servicecolor.Ref {
				return &servicecolor.Ref{Variant: servicecolor.FixedRef{Value: c}}
			}
			colors := func(key *enumeration.Key) []*servicecolor.Ref {
				GinkgoHelper()
				Expect(key).ToNot(BeNil())
				var e enumeration.Enumeration
				Expect(
					gorp.BindValue(gorp.NewRetrieve[enumeration.Key, *enumeration.Enumeration]().
						Where(gorp.MatchKeys[enumeration.Key, *enumeration.Enumeration](*key)),
						&e).
						Exec(ctx, db),
				).To(Succeed())
				return lo.Map(
					e.Entries,
					func(e enumeration.Entry, _ int) *servicecolor.Ref {
						return e.Color
					},
				)
			}
			retrieve := func(key symbol.Key) symbol.Symbol {
				GinkgoHelper()
				var sym symbol.Symbol
				Expect(gorp.BindValue(gorp.NewRetrieve[symbol.Key, *symbol.Symbol]().
					Where(gorp.MatchKeys[symbol.Key, *symbol.Symbol](key)), &sym).
					Exec(ctx, db)).To(Succeed())
				return sym
			}
			var (
				red   = color.Color{R: 220, G: 40, B: 40, A: 255}
				blue  = color.Color{R: 40, G: 80, B: 220, A: 128}
				green = color.Color{R: 40, G: 200, B: 90, A: 255}
			)
			redVent := nodes["Red vent"]
			Expect(redVent.Spec.Variant).To(Equal(symbol.CustomRef{Key: vent.Key}))
			Expect(colors(redVent.States[0].Enumeration)).
				To(Equal([]*servicecolor.Ref{fixedRef(blue), fixedRef(red)}))
			state, ok := retrieve(vent.Key).Data.States[0].Variant.(symbol.EnumerationState)
			Expect(ok).To(BeTrue())
			Expect(colors(state.Enumeration)).
				To(Equal([]*servicecolor.Ref{fixedRef(blue), fixedRef(green)}))
			white, ok := nodes["White vent"].Spec.Variant.(symbol.CustomRef)
			Expect(ok).To(BeTrue())
			Expect(white.Key).ToNot(Equal(vent.Key))
			copied := retrieve(white.Key)
			Expect(copied.Name).To(Equal("Vent valve (Custom nodes)"))
			Expect(copied.Data.Commands).To(HaveLen(2))
			Expect(nodes["Plain actuator"].States).To(HaveLen(1))
			Expect(retrieve(plain.Key).Data.Commands).To(HaveLen(2))
			Expect(nodes["Missing actuator"].Spec.Variant).
				To(BeAssignableToTypeOf(symbol.MissingRef{}))
			tankCopy, ok := nodes["Red tank"].Spec.Variant.(symbol.CustomRef)
			Expect(ok).To(BeTrue())
			Expect(tankCopy.Key).ToNot(Equal(tank.Key))
			paint := &symbol.Paint{Variant: symbol.ColorPaint{Value: *fixedRef(red)}}
			Expect(retrieve(tankCopy.Key).Data.Looks[0].Fill).To(Equal(paint))
		},
	)
})

var _ = Describe("A store from core/v0.62.0", func() {
	It("Should draw each equipment node as a symbol node", func(ctx SpecContext) {
		db := openShipped(ctx)
		vent := decodeReleased[v4.Symbol]("symbol_vent_valve.hex")
		tank := decodeReleased[v4.Symbol]("symbol_tank.hex")
		Expect(gorp.NewCreate[v4.Key, *v4.Symbol]().
			Entries(&[]*v4.Symbol{&vent, &tank}).
			Exec(ctx, db)).To(Succeed())
		stored := decodeReleased[v13.Schematic]("equipment.hex")
		Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		openService(ctx, db)
		var sc schematic.Schematic
		Expect(gorp.BindValue(gorp.NewRetrieve[schematic.Key, *schematic.Schematic]().
			Where(gorp.MatchKeys[schematic.Key, *schematic.Schematic](stored.Key)),
			&sc).
			Exec(ctx, db)).To(Succeed())
		Expect(sc.Nodes).To(HaveLen(len(stored.Nodes)))
		names := set.New(lo.Map(
			symbol.Builtins(),
			func(b symbol.Builtin, _ int) string { return b.Name },
		)...)
		light := symbol.RefVariant(symbol.BuiltinRef{Name: "light"})
		var symbols, unlabeled []schematic.SymbolNodeConfig
		nodes := map[string]schematic.SymbolNodeConfig{}
		for _, n := range sc.Nodes {
			cfg, ok := n.Config.Variant.(schematic.SymbolNodeConfig)
			if !ok {
				continue
			}
			if ref, ok := cfg.Spec.Variant.(symbol.BuiltinRef); ok {
				Expect(names.Contains(ref.Name)).To(BeTrue(), ref.Name)
			}
			// The label draws the name of its node.
			Expect(cfg.Label.Text).To(BeEmpty())
			Expect(cfg.Label.Hidden).To(BeFalse())
			symbols = append(symbols, cfg)
			nodes[n.Name] = cfg
			if n.Name == "" && cfg.Spec.Variant == light {
				unlabeled = append(unlabeled, cfg)
			}
		}
		Expect(symbols).To(HaveLen(len(stored.Nodes)))
		match := func(label string) *symbol.Matcher {
			GinkgoHelper()
			Expect(nodes[label].States).To(HaveLen(1))
			return nodes[label].States[0].Match
		}
		Expect(match("Default threshold")).To(BeNil())
		Expect(match("Empty threshold")).To(BeNil())
		within := &symbol.Matcher{Variant: symbol.WithinMatcher{
			Bounds: spatial.Bounds{Lower: 10, Upper: 20},
		}}
		Expect(match("Differing threshold")).To(Equal(within))
		Expect(match("Inverted threshold")).To(Equal(within))
		Expect(nodes["custom_actuator"].Spec.Variant).
			To(Equal(symbol.CustomRef{Key: vent.Key}))
		Expect(nodes["custom_static"].Spec.Variant).
			To(Equal(symbol.CustomRef{Key: tank.Key}))
		Expect(nodes["Missing static"].Spec.Variant).
			To(Equal(symbol.MissingRef{Key: "e040ea6d-24f5-4e8d-ba3a-fc1143909e72"}))
		Expect(nodes["Normally open"].Spec.Variant).
			To(Equal(symbol.BuiltinRef{Name: "normally_open_solenoid_valve"}))
		Expect(nodes["Red filter"].Scale).To(Equal(1.5))
		red := color.Color{R: 220, G: 40, B: 40, A: 255}
		Expect(nodes["Red filter"].Color).To(HaveValue(Equal(servicecolor.Ref{
			Variant: servicecolor.FixedRef{Value: red},
		})))
		source := func(label string) schematic.SourceVariant {
			GinkgoHelper()
			Expect(nodes[label].States).To(HaveLen(1))
			return nodes[label].States[0].Source.Variant
		}
		// The capture's channel keys: valve_cmd, then gone_state, which it deleted.
		command, deleted := channel.Key(1048584), channel.Key(1048586)
		Expect(source("Deleted channel")).To(Equal(schematic.ChannelSource{
			Key:     &deleted,
			Command: &command,
		}))
		Expect(source("No channels")).To(Equal(schematic.ChannelSource{}))
		Expect(nodes["Styled pump"].StalenessTimeout).To(Equal(10 * telem.Second))
		for label, node := range nodes {
			if label != "Styled pump" {
				Expect(node.StalenessTimeout).To(Equal(30*telem.Second), label)
			}
		}
		Expect(nodes["Styled pump"].Control.Hidden).To(BeFalse())
		on := nodes["Manual enabled=True clickable=False"]
		Expect(on.Disabled).To(BeTrue())
		Expect(source("Manual enabled=True clickable=False")).
			To(Equal(schematic.LocalSource{Value: 1}))
		Expect(nodes["Manual enabled=False clickable=True"].Disabled).To(BeFalse())
		Expect(unlabeled).To(HaveLen(1))
		onColor := func(key *enumeration.Key) (string, *servicecolor.Ref) {
			GinkgoHelper()
			Expect(key).ToNot(BeNil())
			var e enumeration.Enumeration
			Expect(
				gorp.BindValue(gorp.NewRetrieve[enumeration.Key, *enumeration.Enumeration]().
					Where(gorp.MatchKeys[enumeration.Key, *enumeration.Enumeration](*key)),
					&e).
					Exec(ctx, db),
			).To(Succeed())
			Expect(e.Entries).To(HaveLen(2))
			return e.Name, e.Entries[1].Color
		}
		fixedRef := func(c color.Color) *servicecolor.Ref {
			return &servicecolor.Ref{Variant: servicecolor.FixedRef{Value: c}}
		}
		name, lit := onColor(nodes["On color"].States[0].Enumeration)
		Expect(name).To(Equal("Light: On color"))
		Expect(lit).To(Equal(fixedRef(red)))
		Expect(nodes["Same on color"].States[0].Enumeration).
			To(Equal(nodes["On color"].States[0].Enumeration))
		name, lit = onColor(unlabeled[0].States[0].Enumeration)
		Expect(name).To(Equal("Light: Equipment"))
		Expect(lit).To(Equal(fixedRef(color.Color{R: 40, G: 80, B: 220, A: 255})))
		Expect(nodes["light"].States[0].Enumeration).To(BeNil())
		redVent := nodes["Red vent"]
		Expect(redVent.Spec.Variant).To(Equal(symbol.CustomRef{Key: vent.Key}))
		name, lit = onColor(redVent.States[0].Enumeration)
		Expect(name).To(Equal("Vent valve: Red vent"))
		Expect(lit).To(Equal(fixedRef(red)))
		Expect(nodes["Red vent twin"].States[0].Enumeration).
			To(Equal(redVent.States[0].Enumeration))
		Expect(nodes["Vent equal overrides"].Spec.Variant).
			To(Equal(symbol.CustomRef{Key: vent.Key}))
		Expect(nodes["Vent equal overrides"].States[0].Enumeration).To(BeNil())
		Expect(nodes["Missing actuator"].Spec.Variant).
			To(Equal(symbol.MissingRef{Key: "8c10471e-6e57-4560-9f38-8d68d58ee6d5"}))
		ref, ok := nodes["Red tank custom"].Spec.Variant.(symbol.CustomRef)
		Expect(ok).To(BeTrue())
		var tankCopy symbol.Symbol
		Expect(gorp.BindValue(gorp.NewRetrieve[symbol.Key, *symbol.Symbol]().
			Where(gorp.MatchKeys[symbol.Key, *symbol.Symbol](ref.Key)), &tankCopy).
			Exec(ctx, db)).To(Succeed())
		Expect(tankCopy.Name).To(Equal("Tank (Equipment)"))
		Expect(tankCopy.Group).To(Equal(tank.Group))
		paint := &symbol.Paint{Variant: symbol.ColorPaint{Value: *fixedRef(red)}}
		Expect(tankCopy.Data.Looks).To(HaveLen(1))
		Expect(tankCopy.Data.Looks[0].Fill).To(Equal(paint))
		Expect(tankCopy.Data.Looks[0].Stroke).To(Equal(paint))
	})

	It("Should keep each group box where it is, with its outline and its lock", func(
		ctx SpecContext,
	) {
		db := openShipped(ctx)
		stored := decodeReleased[v13.Schematic]("locked_groups.hex")
		Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		openService(ctx, db)
		sc := retrieveSchematic(ctx, db, stored.Key)
		locked := lo.FilterMap(sc.Nodes, func(n schematic.Node, _ int) (string, bool) {
			return n.Key, n.Locked
		})
		Expect(locked).To(Equal([]string{"locked"}))
		var box schematic.GroupBoxNodeConfig
		box.SetDefaults()
		box.Label.Hidden = true
		box.Padding = &schematic.Padding{Top: 40, Right: 20, Bottom: 20, Left: 20}
		for i, x := range map[int]float64{0: 0, 3: 400} {
			Expect(sc.Nodes[i].Config.Variant).To(Equal(box))
			Expect(sc.Nodes[i].Position).To(Equal(spatial.XY{X: x}))
		}
		parents := lo.Map(sc.Nodes, func(n schematic.Node, _ int) *string {
			return n.Parent
		})
		Expect(parents).To(Equal([]*string{
			nil, new("locked"), new("locked"), nil, new("open"),
		}))
	})

	It("Should name each node after its label and each line nothing", func(
		ctx SpecContext,
	) {
		db := openShipped(ctx)
		stored := decodeReleased[v13.Schematic]("shared_points.hex")
		Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		openService(ctx, db)
		sc := retrieveSchematic(ctx, db, stored.Key)
		Expect(lo.Map(sc.Nodes, func(n schematic.Node, _ int) string {
			return n.Name
		})).To(Equal([]string{
			"Tank", "Vent A", "Vent B", "Vent C", "Drain A", "Drain B",
		}))
		tank, ok := sc.Nodes[0].Config.Variant.(schematic.TankNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(tank.Label.Text).To(BeEmpty())
		Expect(tank.Label.Hidden).To(BeFalse())
		for _, e := range sc.Edges {
			Expect(e.Name).To(BeEmpty())
		}
	})

	It("Should keep each line on the handle that it shares", func(ctx SpecContext) {
		db := openShipped(ctx)
		stored := decodeReleased[v13.Schematic]("shared_points.hex")
		Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		openService(ctx, db)
		sc := retrieveSchematic(ctx, db, stored.Key)
		at := func(node, param string) schematic.Handle {
			return schematic.Handle{Node: node, Param: param}
		}
		ends := lo.Map(sc.Edges, func(e schematic.Edge, _ int) [2]schematic.Handle {
			return [2]schematic.Handle{e.Source, e.Target}
		})
		Expect(ends).To(Equal([][2]schematic.Handle{
			{at("vent_a", "2"), at("tank", "1")},
			{at("vent_b", "2"), at("tank", "1")},
			{at("tank", "1"), at("vent_c", "1")},
			{at("tank", "4"), at("drain_a", "2")},
			{at("drain_b", "1"), at("tank", "4")},
			{at("vent_a", "1"), at("drain_a", "1")},
		}))
		Expect(sc.Nodes).To(HaveLen(len(stored.Nodes)))
	})

	It("Should give each line that has the key of a valve a new key", func(
		ctx SpecContext,
	) {
		db := openShipped(ctx)
		stored := decodeReleased[v13.Schematic]("colliding_keys.hex")
		Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		openService(ctx, db)
		sc := retrieveSchematic(ctx, db, stored.Key)
		keys := elementKeys(sc)
		Expect(lo.Uniq(keys)).To(Equal(keys))
		Expect(keys[:len(sc.Nodes)]).To(Equal([]string{
			"tank", "vent_a", "vent_b", "vent_c", "drain_a", "drain_b",
		}))
		for i, old := range stored.Edges[3:5] {
			line := sc.Edges[3+i]
			Expect(MustSucceed(uuid.Parse(line.Key)).String()).To(Equal(line.Key))
			Expect(line.Source).To(Equal(old.Source))
			Expect(line.Target).To(Equal(old.Target))
			cfg := MustSucceed(v14.MigrateEdgeConfig(ctx, old.Config))
			Expect(line.Config).To(Equal(cfg))
		}
	})
})

// elementKeys returns the keys of the nodes of s, then the keys of its edges.
func elementKeys(s schematic.Schematic) []string {
	return slices.Concat(
		lo.Map(s.Nodes, func(n schematic.Node, _ int) string { return n.Key }),
		lo.Map(s.Edges, func(e schematic.Edge, _ int) string { return e.Key }),
	)
}

var _ = Describe("Stored v13 state overrides", func() {
	var (
		red    = color.Color{R: 220, G: 40, B: 40, A: 255}
		yellow = color.Color{R: 220, G: 200, B: 40, A: 255}
		white  = color.Color{R: 255, G: 255, B: 255, A: 255}
		// ventActive is the active color of the stored vent valve.
		ventActive = color.Color{R: 40, G: 200, B: 90, A: 255}
	)
	// paint returns the states of the stored vent valve with the body of state i in
	// strokes[i] and fills[i].
	paint := func(vent v4.Symbol, strokes, fills []color.Color) []v4.State {
		states := slices.Clone(vent.Data.States)
		for i := range states {
			states[i].Regions = slices.Clone(states[i].Regions)
			states[i].Regions[0].StrokeColor = new(strokes[i])
			states[i].Regions[0].FillColor = new(fills[i])
		}
		return states
	}
	// upgrade stores a node that draws the vent valve for each set of overrides that
	// edit returns, opens the service, and returns the vent and the upgraded nodes.
	upgrade := func(
		ctx SpecContext,
		edit func(vent v4.Symbol) [][]v4.State,
	) (*gorp.DB, v4.Symbol, []schematic.SymbolNodeConfig) {
		GinkgoHelper()
		db := openShipped(ctx)
		vent := decodeReleased[v4.Symbol]("symbol_vent_valve.hex")
		Expect(gorp.NewCreate[v4.Key, *v4.Symbol]().Entry(&vent).Exec(ctx, db)).
			To(Succeed())
		stored := v13.Schematic{Key: uuid.New(), Name: "Panel"}
		for i, states := range edit(vent) {
			cfg := v13.CustomActuatorNodeConfig{SpecKey: vent.Key.String()}
			cfg.Label.Label, cfg.StateOverrides = "Vent", states
			stored.Nodes = append(stored.Nodes, v13.Node{
				Key:    strconv.Itoa(i),
				Config: v13.NodeConfig{Variant: cfg},
			})
		}
		Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().Entry(&stored).Exec(ctx, db)).
			To(Succeed())
		openService(ctx, db)
		var sc schematic.Schematic
		Expect(gorp.BindValue(gorp.NewRetrieve[schematic.Key, *schematic.Schematic]().
			Where(gorp.MatchKeys[schematic.Key, *schematic.Schematic](stored.Key)),
			&sc).
			Exec(ctx, db)).To(Succeed())
		return db, vent, lo.Map(
			sc.Nodes,
			func(n schematic.Node, _ int) schematic.SymbolNodeConfig {
				cfg, ok := n.Config.Variant.(schematic.SymbolNodeConfig)
				Expect(ok).To(BeTrue())
				return cfg
			},
		)
	}

	DescribeTable("Should draw the overrides of a node as 0.62 drew them", func(
		ctx SpecContext,
		edit func(vent v4.Symbol) []v4.State,
		copied bool,
		entries []color.Color,
	) {
		db, vent, nodes := upgrade(ctx, func(vent v4.Symbol) [][]v4.State {
			return [][]v4.State{edit(vent)}
		})
		n := nodes[0]
		if copied {
			Expect(n.Spec.Variant).ToNot(Equal(symbol.CustomRef{Key: vent.Key}))
		} else {
			Expect(n.Spec.Variant).To(Equal(symbol.CustomRef{Key: vent.Key}))
		}
		if entries == nil {
			Expect(n.States[0].Enumeration).To(BeNil())
			return
		}
		Expect(n.States[0].Enumeration).ToNot(BeNil())
		var e enumeration.Enumeration
		Expect(
			gorp.BindValue(gorp.NewRetrieve[enumeration.Key, *enumeration.Enumeration]().
				Where(gorp.MatchKeys[enumeration.Key, *enumeration.Enumeration](
					*n.States[0].Enumeration,
				)), &e).
				Exec(ctx, db),
		).To(Succeed())
		Expect(e.Name).To(Equal("Vent valve: Vent"))
		Expect(lo.Map(e.Entries, func(e enumeration.Entry, _ int) servicecolor.Ref {
			return *e.Color
		})).To(Equal(lo.Map(entries, func(c color.Color, _ int) servicecolor.Ref {
			return servicecolor.Ref{Variant: servicecolor.FixedRef{Value: c}}
		})))
	},
		Entry("overrides equal to the symbol", func(vent v4.Symbol) []v4.State {
			return vent.Data.States
		}, false, nil),
		Entry("new entry colors", func(vent v4.Symbol) []v4.State {
			c := []color.Color{red, yellow}
			return paint(vent, c, c)
		}, false, []color.Color{red, yellow}),
		Entry("an override of the first state alone", func(vent v4.Symbol) []v4.State {
			c := []color.Color{red, yellow}
			return paint(vent, c, c)[:1]
		}, false, []color.Color{red, ventActive}),
		Entry("more overrides than states", func(vent v4.Symbol) []v4.State {
			c := []color.Color{red, yellow}
			return append(paint(vent, c, c), v4.State{Key: "extra"})
		}, false, []color.Color{red, yellow}),
		Entry("a fill that no entry carries", func(vent v4.Symbol) []v4.State {
			return paint(vent, []color.Color{red, yellow}, []color.Color{white, white})
		}, true, nil),
	)

	It(
		"Should give nodes with the same symbol and overrides one copy with the "+
			"commands of the symbol",
		func(ctx SpecContext) {
			db, vent, nodes := upgrade(ctx, func(vent v4.Symbol) [][]v4.State {
				states := paint(
					vent,
					[]color.Color{red, yellow},
					[]color.Color{white, white},
				)
				return [][]v4.State{states, states}
			})
			Expect(nodes[1].Spec).To(Equal(nodes[0].Spec))
			ref, ok := nodes[0].Spec.Variant.(symbol.CustomRef)
			Expect(ok).To(BeTrue())
			Expect(ref.Key).ToNot(Equal(vent.Key))
			var copied symbol.Symbol
			Expect(gorp.BindValue(gorp.NewRetrieve[symbol.Key, *symbol.Symbol]().
				Where(gorp.MatchKeys[symbol.Key, *symbol.Symbol](ref.Key)), &copied).
				Exec(ctx, db)).To(Succeed())
			Expect(copied.Name).To(Equal("Vent valve (Panel)"))
			Expect(copied.Group).To(Equal(vent.Group))
			Expect(copied.Data.Commands).To(HaveLen(2))
		},
	)

	It(
		"Should number the later copies of a symbol in node order",
		func(ctx SpecContext) {
			grey := color.Color{R: 128, G: 128, B: 128, A: 255}
			db, _, nodes := upgrade(ctx, func(vent v4.Symbol) [][]v4.State {
				strokes := []color.Color{red, yellow}
				return [][]v4.State{
					paint(vent, strokes, []color.Color{white, white}),
					paint(vent, strokes, []color.Color{grey, grey}),
					paint(vent, strokes, []color.Color{white, white}),
				}
			})
			names := lo.Map(nodes, func(n schematic.SymbolNodeConfig, _ int) string {
				var copied symbol.Symbol
				Expect(gorp.BindValue(gorp.NewRetrieve[symbol.Key, *symbol.Symbol]().
					Where(gorp.MatchKeys[symbol.Key, *symbol.Symbol](
						as[symbol.CustomRef](n.Spec.Variant).Key,
					)), &copied).
					Exec(ctx, db)).To(Succeed())
				return copied.Name
			})
			Expect(names).To(Equal([]string{
				"Vent valve (Panel)",
				"Vent valve (Panel 2)",
				"Vent valve (Panel)",
			}))
		},
	)

	It("Should give an actuator node its own copy when a static node of an earlier "+
		"schematic has the same symbol and overrides", func(ctx SpecContext) {
		db := openShipped(ctx)
		vent := decodeReleased[v4.Symbol]("symbol_vent_valve.hex")
		vent.Data.Variant = "static"
		Expect(gorp.NewCreate[v4.Key, *v4.Symbol]().Entry(&vent).Exec(ctx, db)).
			To(Succeed())
		c := []color.Color{red, yellow}
		overrides := paint(vent, c, []color.Color{white, white})[:1]
		var static v13.CustomStaticNodeConfig
		static.SpecKey, static.StateOverrides = vent.Key.String(), overrides
		var actuator v13.CustomActuatorNodeConfig
		actuator.SpecKey, actuator.StateOverrides = vent.Key.String(), overrides
		// The keys order the schematics in the upgrade.
		stored := []*v13.Schematic{
			{
				Key:   uuid.MustParse("00000000-0000-0000-0000-000000000001"),
				Name:  "Panel",
				Nodes: []v13.Node{{Key: "a", Config: v13.NodeConfig{Variant: static}}},
			},
			{
				Key:  uuid.MustParse("00000000-0000-0000-0000-000000000002"),
				Name: "Panel",
				Nodes: []v13.Node{
					{Key: "a", Config: v13.NodeConfig{Variant: actuator}},
				},
			},
		}
		Expect(
			gorp.NewCreate[v13.Key, *v13.Schematic]().Entries(&stored).Exec(ctx, db),
		).
			To(Succeed())
		openService(ctx, db)
		commands := lo.Map(stored, func(old *v13.Schematic, _ int) int {
			var sc schematic.Schematic
			Expect(
				gorp.BindValue(gorp.NewRetrieve[schematic.Key, *schematic.Schematic]().
					Where(gorp.MatchKeys[schematic.Key, *schematic.Schematic](old.Key)),
					&sc).
					Exec(ctx, db),
			).To(Succeed())
			ref := as[symbol.CustomRef](
				as[schematic.SymbolNodeConfig](sc.Nodes[0].Config.Variant).Spec.Variant,
			)
			Expect(ref.Key).ToNot(Equal(vent.Key))
			var copied symbol.Symbol
			Expect(gorp.BindValue(gorp.NewRetrieve[symbol.Key, *symbol.Symbol]().
				Where(gorp.MatchKeys[symbol.Key, *symbol.Symbol](ref.Key)), &copied).
				Exec(ctx, db)).To(Succeed())
			return len(copied.Data.Commands)
		})
		Expect(commands).To(Equal([]int{0, 2}))
	})

	It("Should give a custom_static node no record for overrides of states that it "+
		"never draws", func(ctx SpecContext) {
		db := openShipped(ctx)
		vent := decodeReleased[v4.Symbol]("symbol_vent_valve.hex")
		vent.Data.Variant = "static"
		Expect(gorp.NewCreate[v4.Key, *v4.Symbol]().Entry(&vent).Exec(ctx, db)).
			To(Succeed())
		states := slices.Clone(vent.Data.States)
		states[1].Regions = slices.Clone(states[1].Regions)
		states[1].Regions[0].FillColor = new(white)
		cfg := v13.CustomStaticNodeConfig{SpecKey: vent.Key.String()}
		cfg.StateOverrides = states
		stored := v13.Schematic{
			Key:   uuid.New(),
			Name:  "Panel",
			Nodes: []v13.Node{{Key: "a", Config: v13.NodeConfig{Variant: cfg}}},
		}
		Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().Entry(&stored).Exec(ctx, db)).
			To(Succeed())
		openService(ctx, db)
		var sc schematic.Schematic
		Expect(gorp.BindValue(gorp.NewRetrieve[schematic.Key, *schematic.Schematic]().
			Where(gorp.MatchKeys[schematic.Key, *schematic.Schematic](stored.Key)),
			&sc).
			Exec(ctx, db)).To(Succeed())
		n := as[schematic.SymbolNodeConfig](sc.Nodes[0].Config.Variant)
		Expect(n.Spec.Variant).To(Equal(symbol.CustomRef{Key: vent.Key}))
		Expect(n.States).To(HaveEach(HaveField("Enumeration", BeNil())))
		Expect(gorp.NewRetrieve[symbol.Key, *symbol.Symbol]().Count(ctx, db)).
			To(Equal(1))
	})
})

// paints is the stroke and fill that a part shows.
type paints struct{ Stroke, Fill *color.Color }

// drawing returns the paints that spec shows at each value of entries, for each part by
// its selectors, after its looks apply in order.
func drawing(
	spec symbol.Spec,
	entries []enumeration.Entry,
) map[float64]map[string]paints {
	GinkgoHelper()
	selectors := lo.SliceToMap(spec.Parts, func(p symbol.Part) (string, string) {
		return p.Key, strings.Join(slices.Sorted(slices.Values(p.Selectors)), " ")
	})
	resolve := func(p *symbol.Paint, e enumeration.Entry) *color.Color {
		GinkgoHelper()
		var ref *servicecolor.Ref
		switch v := p.Variant.(type) {
		case symbol.EntryPaint:
			ref = e.Color
		case symbol.ColorPaint:
			ref = &v.Value
		}
		if ref == nil {
			return nil
		}
		return new(as[servicecolor.FixedRef](ref.Variant).Value)
	}
	out := map[float64]map[string]paints{}
	for _, e := range entries {
		parts := map[string]paints{}
		for _, l := range spec.Looks {
			if l.When != nil && !slices.Contains(
				as[symbol.EqualsCondition](l.When.Variant).Values,
				e.Value,
			) {
				continue
			}
			p := parts[selectors[*l.Part]]
			if l.Stroke != nil {
				p.Stroke = resolve(l.Stroke, e)
			}
			if l.Fill != nil {
				p.Fill = resolve(l.Fill, e)
			}
			parts[selectors[*l.Part]] = p
		}
		maps.DeleteFunc(parts, func(_ string, p paints) bool {
			return p.Stroke == nil && p.Fill == nil
		})
		out[e.Value] = parts
	}
	return out
}

var _ = Describe("Imported v13 state overrides", func() {
	var (
		blue   = color.Color{R: 40, G: 80, B: 220, A: 255}
		green  = color.Color{R: 40, G: 200, B: 90, A: 255}
		red    = color.Color{R: 220, G: 40, B: 40, A: 255}
		yellow = color.Color{R: 220, G: 200, B: 40, A: 255}
		white  = color.Color{R: 255, G: 255, B: 255, A: 255}
		black  = color.Color{A: 255}
	)
	// region returns a region that paints the shapes of class key.
	region := func(key string, stroke, fill *color.Color) v4.Region {
		return v4.Region{
			Key:         key,
			Name:        key,
			Selectors:   []string{"." + key},
			StrokeColor: stroke,
			FillColor:   fill,
		}
	}
	// valve returns an actuator with the shapes a, b, and c, and a state for each list
	// of regions.
	valve := func(regions ...[]v4.Region) v4.Spec {
		s := v4.Spec{
			Variant: "actuator",
			Scale:   1,
			SVG: `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">` +
				`<rect class="a"/><rect class="b"/><rect class="c"/></svg>`,
		}
		for i, r := range regions {
			s.States = append(s.States, v4.State{
				Key:     []string{"off", "on"}[i],
				Name:    []string{"Off", "On"}[i],
				Regions: r,
			})
		}
		return s
	}
	states := func(regions ...[]v4.Region) []v4.State { return valve(regions...).States }
	var (
		plain = valve(
			[]v4.Region{region("a", &blue, &blue)},
			[]v4.Region{region("a", &green, &green)},
		)
		acb = valve(
			[]v4.Region{
				region("a", &blue, &blue),
				region("c", &blue, &blue),
				region("b", &black, nil),
			},
			[]v4.Region{
				region("c", &green, &green),
				region("a", &green, &green),
				region("b", &black, nil),
			},
		)
		whiteFill = valve(
			[]v4.Region{region("a", &blue, &white)},
			[]v4.Region{region("a", &green, &white)},
		)
		// newFill draws plain with a fill that no entry carries, which only a copy can.
		newFill = states(
			[]v4.Region{region("a", &red, &white)},
			[]v4.Region{region("a", &yellow, &white)},
		)
	)
	// tank is a static symbol with one state, which a custom actuator actuates.
	tank := valve([]v4.Region{region("a", &blue, &blue)})
	tank.Variant = "static"
	// look is what a node draws: its symbol, and the entries that its state draws with.
	type look struct {
		symbol  symbol.Symbol
		entries enumeration.Enumeration
	}
	// lookOf returns the look of n, the single symbol node of the schematic with key.
	lookOf := func(ctx SpecContext, db *gorp.DB, key schematic.Key) look {
		GinkgoHelper()
		var sc schematic.Schematic
		Expect(gorp.BindValue(gorp.NewRetrieve[schematic.Key, *schematic.Schematic]().
			Where(gorp.MatchKeys[schematic.Key, *schematic.Schematic](key)), &sc).
			Exec(ctx, db)).To(Succeed())
		n := as[schematic.SymbolNodeConfig](sc.Nodes[0].Config.Variant)
		var l look
		Expect(gorp.BindValue(gorp.NewRetrieve[symbol.Key, *symbol.Symbol]().
			Where(gorp.MatchKeys[symbol.Key, *symbol.Symbol](
				as[symbol.CustomRef](n.Spec.Variant).Key,
			)), &l.symbol).
			Exec(ctx, db)).To(Succeed())
		e := as[symbol.EnumerationState](l.symbol.Data.States[0].Variant).Enumeration
		if n.States[0].Enumeration != nil {
			e = n.States[0].Enumeration
		}
		Expect(
			gorp.BindValue(gorp.NewRetrieve[enumeration.Key, *enumeration.Enumeration]().
				Where(gorp.MatchKeys[enumeration.Key, *enumeration.Enumeration](*e)),
				&l.entries).
				Exec(ctx, db),
		).To(Succeed())
		return l
	}

	// panel returns a schematic with one custom node that draws the symbol with key
	// and has overrides.
	panel := func(key symbol.Key, overrides []v4.State) v13.Schematic {
		var cfg v13.CustomActuatorNodeConfig
		cfg.SetDefaults()
		cfg.SpecKey, cfg.Label.Label = key.String(), "Vent"
		cfg.StateOverrides = overrides
		return v13.Schematic{
			Key:   uuid.New(),
			Name:  "Panel",
			Nodes: []v13.Node{{Key: "a", Config: v13.NodeConfig{Variant: cfg}}},
		}
	}
	// all allows every record.
	all := func(resource.ID) bool { return true }
	// importFile imports old as a file through svc into a new project, for a user that
	// can retrieve what retrievable allows, and returns the key of the schematic it
	// makes.
	importFile := func(
		ctx SpecContext,
		db *gorp.DB,
		svc *schematic.Service,
		old v13.Schematic,
		retrievable func(resource.ID) bool,
	) schematic.Key {
		GinkgoHelper()
		projects := MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
		proj := project.Project{Name: "Plant"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return projects.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
		env := imex.Envelope{Version: v13.Version, Type: "schematic", Name: old.Name}
		Expect(env.Encode(old)).To(Succeed())
		write := MustSucceed(svc.Decode(ctx, WireRoundTrip(env)))
		var id resource.ID
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			id, err = write(ctx, tx, imex.ImportOptions{
				Parent:        proj.ResourceID(),
				RenameIfTaken: true,
				Retrievable:   retrievable,
			})
			return err
		})).To(Succeed())
		return MustSucceed(uuid.Parse(id.Key))
	}

	DescribeTable(
		"Should leave a node on its symbol when retrievable rejects",
		func(ctx SpecContext, retrievable func(symbol.Symbol) func(resource.ID) bool) {
			db := openShipped(ctx)
			sym := v4.Symbol{Key: uuid.New(), Name: "Valve", Data: plain}
			Expect(gorp.NewCreate[v4.Key, *v4.Symbol]().Entry(&sym).Exec(ctx, db)).
				To(Succeed())
			svc := openService(ctx, db)
			var stored symbol.Symbol
			Expect(gorp.BindValue(gorp.NewRetrieve[symbol.Key, *symbol.Symbol]().
				Where(gorp.MatchKeys[symbol.Key, *symbol.Symbol](sym.Key)), &stored).
				Exec(ctx, db)).To(Succeed())
			key := importFile(
				ctx,
				db,
				svc,
				panel(sym.Key, newFill),
				retrievable(stored),
			)
			var sc schematic.Schematic
			Expect(svc.NewRetrieve().
				Where(schematic.MatchKeys(key)).
				Entry(&sc).
				Exec(ctx, db)).To(Succeed())
			n := as[schematic.SymbolNodeConfig](sc.Nodes[0].Config.Variant)
			Expect(n.Spec.Variant).To(Equal(symbol.CustomRef{Key: sym.Key}))
			Expect(n.States[0].Enumeration).To(BeNil())
			Expect(MustSucceed(
				gorp.NewRetrieve[symbol.Key, *symbol.Symbol]().Count(ctx, db),
			)).To(Equal(1))
		},
		Entry("the symbol", func(s symbol.Symbol) func(resource.ID) bool {
			return func(id resource.ID) bool { return id != symbol.ResourceID(s.Key) }
		}),
		Entry(
			"the enumeration of the symbol",
			func(s symbol.Symbol) func(resource.ID) bool {
				e := as[symbol.EnumerationState](s.Data.States[0].Variant).Enumeration
				return func(id resource.ID) bool { return id != enumeration.ResourceID(*e) }
			},
		),
		Entry(
			"anything, with no retrievable check",
			func(symbol.Symbol) func(resource.ID) bool {
				return nil
			},
		),
	)

	It("Should import a custom actuator on a symbol with no states with a copy that "+
		"keeps its state binding", func(ctx SpecContext) {
		db := openShipped(ctx)
		sym := v4.Symbol{Key: uuid.New(), Name: "Plain", Data: v4.Spec{
			Variant: "static",
			Scale:   1,
			SVG:     `<svg><rect class="a"/></svg>`,
		}}
		Expect(gorp.NewCreate[v4.Key, *v4.Symbol]().Entry(&sym).Exec(ctx, db)).
			To(Succeed())
		svc := openService(ctx, db)
		key := importFile(ctx, db, svc, panel(sym.Key, nil), all)
		var sc schematic.Schematic
		Expect(svc.NewRetrieve().
			Where(schematic.MatchKeys(key)).
			Entry(&sc).
			Exec(ctx, db)).To(Succeed())
		n := as[schematic.SymbolNodeConfig](sc.Nodes[0].Config.Variant)
		Expect(as[symbol.CustomRef](n.Spec.Variant).Key).ToNot(Equal(sym.Key))
		Expect(n.States).To(ConsistOf(HaveField("Key", "active")))
	})

	It("Should import a node whose symbol the Core lacks with a missing symbol",
		func(ctx SpecContext) {
			db := openShipped(ctx)
			svc := openService(ctx, db)
			key := importFile(ctx, db, svc, panel(uuid.New(), plain.States), all)
			var sc schematic.Schematic
			Expect(svc.NewRetrieve().
				Where(schematic.MatchKeys(key)).
				Entry(&sc).
				Exec(ctx, db)).To(Succeed())
			n := as[schematic.SymbolNodeConfig](sc.Nodes[0].Config.Variant)
			Expect(n.Spec.Variant).To(BeAssignableToTypeOf(symbol.MissingRef{}))
		})

	It("Should give a custom actuator on a stored static symbol the copy that the "+
		"upgrade gives it", func(ctx SpecContext) {
		sym := v4.Symbol{Key: uuid.New(), Name: "Tank", Data: tank}
		old := panel(sym.Key, states([]v4.Region{region("a", &red, &white)}))
		upgradedDB := openShipped(ctx)
		Expect(gorp.NewCreate[v4.Key, *v4.Symbol]().Entry(&sym).Exec(ctx, upgradedDB)).
			To(Succeed())
		Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().
			Entry(&old).
			Exec(ctx, upgradedDB)).To(Succeed())
		openService(ctx, upgradedDB)
		upgraded := lookOf(ctx, upgradedDB, old.Key)
		importedDB := openShipped(ctx)
		Expect(gorp.NewCreate[v4.Key, *v4.Symbol]().Entry(&sym).Exec(ctx, importedDB)).
			To(Succeed())
		svc := openService(ctx, importedDB)
		imported := lookOf(ctx, importedDB, importFile(ctx, importedDB, svc, old, all))
		Expect(upgraded.symbol.Key).ToNot(Equal(sym.Key))
		Expect(imported.symbol.Key).ToNot(Equal(sym.Key))
		Expect(imported.entries.Entries).To(Equal(upgraded.entries.Entries))
		Expect(drawing(imported.symbol.Data, imported.entries.Entries)).
			To(Equal(drawing(upgraded.symbol.Data, upgraded.entries.Entries)))
	})

	It("Should keep the sides of the items that a person moved, at upgrade and at "+
		"import", func(ctx SpecContext) {
		db := openShipped(ctx)
		sym := v4.Symbol{Key: uuid.New(), Name: "Valve", Data: plain}
		Expect(gorp.NewCreate[v4.Key, *v4.Symbol]().Entry(&sym).Exec(ctx, db)).
			To(Succeed())
		old := panel(sym.Key, newFill)
		actuator := as[v13.CustomActuatorNodeConfig](old.Nodes[0].Config.Variant)
		actuator.Label.Orientation = spatial.LocationRight
		actuator.Control.Orientation = spatial.LocationLeft
		old.Nodes[0].Config.Variant = actuator
		light := defaults.Fill(v13.LightNodeConfig{OnColor: &red})
		light.Label.Orientation = spatial.LocationRight
		old.Nodes = append(old.Nodes, v13.Node{
			Key:    "b",
			Config: v13.NodeConfig{Variant: light},
		})
		Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		svc := openService(ctx, db)
		placed := func(key schematic.Key) [][]schematic.PlacedItem {
			GinkgoHelper()
			return lo.Map(
				retrieveSchematic(ctx, db, key).Nodes,
				func(n schematic.Node, _ int) []schematic.PlacedItem {
					return as[schematic.SymbolNodeConfig](n.Config.Variant).Places.Items
				},
			)
		}
		label := schematic.PlacedItem{
			Item: schematic.ItemKindLabel,
			Side: spatial.LocationRight,
		}
		control := schematic.PlacedItem{
			Item: schematic.ItemKindControl,
			Side: spatial.LocationLeft,
		}
		want := [][]schematic.PlacedItem{{label, control}, {label}}
		Expect(placed(old.Key)).To(Equal(want))
		Expect(placed(importFile(ctx, db, svc, old, all))).To(Equal(want))
	})

	DescribeTable(
		"Should import an old file with the look that the upgrade gives it",
		func(ctx SpecContext, src v4.Spec, overrides []v4.State, want string) {
			db := openShipped(ctx)
			sym := v4.Symbol{Key: uuid.New(), Name: "Vent valve", Data: src}
			Expect(gorp.NewCreate[v4.Key, *v4.Symbol]().Entry(&sym).Exec(ctx, db)).
				To(Succeed())
			old := panel(sym.Key, overrides)
			Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().Entry(&old).Exec(ctx, db)).
				To(Succeed())
			svc := openService(ctx, db)
			upgraded := lookOf(ctx, db, old.Key)
			imported := lookOf(ctx, db, importFile(ctx, db, svc, old, all))
			// The upgrade took the names that the import gives, so each name that the
			// import makes ends in this number.
			const number = " (1)"
			outcome := func(l look) string {
				switch {
				case l.symbol.Key != sym.Key:
					return "copy"
				case l.entries.Name != sym.Name:
					return "enumeration"
				}
				return "symbol"
			}
			Expect(outcome(upgraded)).To(Equal(want))
			Expect(outcome(imported)).To(Equal(want))
			if want == "symbol" {
				Expect(imported.entries).To(Equal(upgraded.entries))
				return
			}
			if want == "copy" {
				Expect(imported.symbol.Key).ToNot(Equal(upgraded.symbol.Key))
				Expect(imported.symbol.Name).To(Equal(upgraded.symbol.Name + number))
				Expect(imported.symbol.Group).To(Equal(upgraded.symbol.Group))
				Expect(drawing(imported.symbol.Data, imported.entries.Entries)).
					To(Equal(drawing(upgraded.symbol.Data, upgraded.entries.Entries)))
				return
			}
			Expect(imported.entries.Name).To(Equal(upgraded.entries.Name + number))
			Expect(imported.entries.Entries).To(Equal(upgraded.entries.Entries))
		},
		Entry("overrides equal to the symbol", plain, plain.States, "symbol"),
		Entry("new entry colors", plain, states(
			[]v4.Region{region("a", &red, &red)},
			[]v4.Region{region("a", &yellow, &yellow)},
		), "enumeration"),
		Entry("an override of the first state alone", plain, states(
			[]v4.Region{region("a", &red, &red)},
		), "enumeration"),
		Entry("new entry colors on regions in another order", acb, states(
			[]v4.Region{
				region("a", &red, &red),
				region("c", &red, &red),
				region("b", &black, nil),
			},
			[]v4.Region{
				region("c", &yellow, &yellow),
				region("a", &yellow, &yellow),
				region("b", &black, nil),
			},
		), "enumeration"),
		Entry("a fill that no entry carries", plain, newFill, "copy"),
		Entry("a fill that no entry carries on regions in another order", acb, states(
			[]v4.Region{
				region("a", &blue, &white),
				region("c", &blue, &blue),
				region("b", &black, nil),
			},
			[]v4.Region{
				region("c", &green, &green),
				region("a", &green, &white),
				region("b", &black, nil),
			},
		), "copy"),
		Entry("a fill that the entries now carry", whiteFill, states(
			[]v4.Region{region("a", &red, &red)},
			[]v4.Region{region("a", &yellow, &yellow)},
		), "copy"),
		Entry("a removed fill", plain, states(
			[]v4.Region{region("a", &red, nil)},
			[]v4.Region{region("a", &yellow, nil)},
		), "copy"),
		Entry(
			"overrides of shapes that the symbol does not paint",
			plain,
			func() []v4.State {
				s := states(
					[]v4.Region{region("a", &red, &red)},
					[]v4.Region{region("a", &yellow, &yellow)},
				)
				s[0].Regions[0].Selectors = []string{".b"}
				s[1].Regions[0].Selectors = []string{"rect:nth-of-type(2)"}
				return s
			}(),
			"copy",
		),
	)
})

var _ = Describe("Stored v13 selects", func() {
	It("Should give each select an enumeration for its options when the service "+
		"opens", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		schematics := versions.NewMigrations(versions.MigrationsConfig{})
		shipped := slices.IndexFunc(schematics, func(m gorp.Migration) bool {
			return m.Key() == v13.NameMigration.Key()
		})
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  types.Name[schematic.Schematic](),
			Migrations: schematics[:shipped+1],
		})).To(Succeed())
		sc := v13.Schematic{
			Key:  uuid.New(),
			Name: "Panel",
			Nodes: []v13.Node{{Key: "a", Config: v13.NodeConfig{
				Variant: v13.SelectNodeConfig{Options: []v13.StateMapping{
					{Key: "on", Name: "On", Value: 1},
				}},
			}}},
		}
		Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().
			Entry(&sc).
			Exec(ctx, db)).To(Succeed())
		enums := MustOpen(
			enumeration.OpenService(ctx, enumeration.ServiceConfig{DB: db}),
		)
		groups := MustOpen(
			group.OpenService(
				ctx,
				group.ServiceConfig{DB: db, NameRules: channeltestutil.NameRules()},
			),
		)
		svc := MustOpen(schematic.OpenService(ctx, schematic.ServiceConfig{
			DB:          db,
			Group:       groups,
			ImEx:        imex.NewService(),
			Channel:     channelSvc,
			Enumeration: enums,
		}))
		var got schematic.Schematic
		Expect(svc.NewRetrieve().
			Where(schematic.MatchKeys(sc.Key)).
			Entry(&got).
			Exec(ctx, db)).To(Succeed())
		sel, ok := got.Nodes[0].Config.Variant.(schematic.SelectNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(sel.Enumeration).ToNot(BeNil())
		var states enumeration.Enumeration
		Expect(enums.NewRetrieve().
			Where(enumeration.MatchKeys(*sel.Enumeration)).
			Entry(&states).
			Exec(ctx, db)).To(Succeed())
		Expect(states.Name).To(Equal("Select: Panel"))
		Expect(states.Entries).To(Equal([]enumeration.Entry{
			{Key: "on", Name: "On", Value: 1},
		}))
	})

	It("Should send the same quantity once its channel gets a unit and moves to "+
		"another one", func(ctx SpecContext) {
		db := openShipped(ctx)
		stored := decodeReleased[v13.Schematic]("valve_panel_a.hex")
		Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		svc := openService(ctx, db)
		const command channel.Key = 1048588
		// expectUnits checks the unit of each select that the panel has.
		expectUnits := func(unit string) {
			GinkgoHelper()
			var units []string
			for _, n := range retrieveSchematic(ctx, db, stored.Key).Nodes {
				if c, ok := n.Config.Variant.(schematic.SelectNodeConfig); ok {
					Expect(c.CommandChannel).To(Equal(command))
					units = append(units, c.Units)
				}
			}
			Expect(units).To(HaveLen(7))
			Expect(units).To(HaveEach(unit))
		}
		expectUnits("")
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.ChangeUnits(ctx, tx, map[channel.Key]channel.UnitChange{
				command: {New: "psi"},
			}, nil)
		})).To(Succeed())
		expectUnits("")
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.ChangeUnits(ctx, tx, map[channel.Key]channel.UnitChange{
				command: {Moved: true, Old: "psi", New: "bar"},
			}, nil)
		})).To(Succeed())
		expectUnits("psi")
	})
})

var _ = Describe("Controls from core/v0.62.2", func() {
	// expectControls checks that each button and the setpoint keep their settings, and
	// that no button shows a state and no setpoint shows step buttons. An import drops
	// the key of each channel that its Core does not have.
	expectControls := func(s schematic.Schematic, imported bool) {
		GinkgoHelper()
		ch := func(key channel.Key) channel.Key {
			if imported {
				return 0
			}
			return key
		}
		plain := defaults.Fill(vis.ButtonConfig{})
		styled := plain
		styled.CommandChannel = ch(1048584)
		styled.OnClickDelay = 500 * telem.Millisecond
		styled.Mode = vis.ButtonModePulse
		styled.FillColor = &servicecolor.Ref{Variant: servicecolor.FixedRef{
			Value: color.Color{R: 220, G: 40, B: 40, A: 255},
		}}
		held := plain
		held.CommandChannel = ch(1048585)
		held.Mode = vis.ButtonModeMomentary
		setpoint := defaults.Fill(vis.SetpointConfig{})
		setpoint.CommandChannel = ch(1048586)
		setpoint.StateChannel = ch(1048587)
		setpoint.StalenessTimeout = 10 * telem.Second
		setpoint.Units = "psi"
		got := make(map[string]any, len(s.Nodes))
		for _, n := range s.Nodes {
			Expect(n.Config.Validate()).To(Succeed(), n.Name)
			switch c := n.Config.Variant.(type) {
			case schematic.ButtonNodeConfig:
				got[n.Name] = c.ButtonConfig
			case schematic.SetpointNodeConfig:
				got[n.Name] = c.SetpointConfig
			}
		}
		Expect(got).To(Equal(map[string]any{
			"Plain": plain, "Styled": styled, "Held": held, "Setpoint": setpoint,
		}))
	}

	It("Should open with no state and no step buttons", func(ctx SpecContext) {
		db := openShipped(ctx)
		stored := decodeRecord[v13.Schematic]("v0.62.2", "controls.hex")
		Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		openService(ctx, db)
		expectControls(retrieveSchematic(ctx, db, stored.Key), false)
	})

	It("Should import from a file with no state and no step buttons",
		func(ctx SpecContext) {
			var id resource.ID
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				id, err = imexSvc.Import(
					ctx,
					tx,
					LoadEnvelope("testdata/released/v0.62.2/controls.json"),
					imex.ImportOptions{
						Parent:        proj.ResourceID(),
						RenameIfTaken: true,
					},
				)
				return err
			})).To(Succeed())
			expectControls(
				retrieveSchematic(ctx, db, MustSucceed(uuid.Parse(id.Key))),
				true,
			)
		})
})
