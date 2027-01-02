// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session_test

import (
	"encoding/json/v2"
	"path"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// sharedTypes are the types of the shared items, the access records, and the
// credentials, in an order in which each file names only records before it.
var sharedTypes = []resource.Type{
	resource.TypeColor,
	resource.TypeEnumeration,
	resource.TypeScale,
	resource.TypeTextStyle,
	resource.TypeLabel,
	resource.TypeSchematicSymbol,
	resource.TypeICD,
	resource.TypeSecret,
	resource.TypeCertificate,
	resource.TypeRole,
	resource.TypePolicy,
}

// core is a service layer with the records that a spec writes to it.
type core struct {
	*service.Layer
	db *gorp.DB
}

func openCore(ctx SpecContext) core {
	GinkgoHelper()
	return openCoreOn(ctx, testutil.NewNode(ctx))
}

func openCoreOn(ctx SpecContext, node testutil.Node) core {
	GinkgoHelper()
	return core{Layer: MustOpenContext(layer.Open(ctx, node)), db: node.DB}
}

func (c core) write(ctx SpecContext, f func(tx gorp.Tx) error) {
	GinkgoHelper()
	Expect(c.db.WithTx(ctx, f)).To(Succeed())
}

// createSecret creates a stored secret with value.
func (c core) createSecret(ctx SpecContext, name, value string) {
	GinkgoHelper()
	s := secret.Secret{Variant: secret.StoredSecret{Base: secret.Base{Name: name}}}
	c.write(ctx, func(tx gorp.Tx) error {
		return c.Secret.NewWriter(tx).Create(ctx, &s, []byte(value))
	})
}

func (c core) createProject(ctx SpecContext, name string) project.Project {
	GinkgoHelper()
	p := project.Project{Name: name}
	c.write(ctx, func(tx gorp.Tx) error {
		return c.Project.NewWriter(tx).Create(ctx, &p)
	})
	return p
}

func (c core) createGroup(ctx SpecContext, g group.Group) group.Group {
	GinkgoHelper()
	c.write(ctx, func(tx gorp.Tx) error {
		return c.Group.NewWriter(tx).Create(ctx, &g)
	})
	return g
}

func (c core) createColor(
	ctx SpecContext,
	name string,
	in *group.Key,
	owner *project.Key,
) color.Named {
	GinkgoHelper()
	n := color.Named{
		Name:    name,
		Light:   MustSucceed(xcolor.Parse("#ff0000")),
		Group:   in,
		Project: owner,
	}
	c.write(ctx, func(tx gorp.Tx) error {
		return c.Color.NewWriter(tx).Create(ctx, &n)
	})
	return n
}

func (c core) files(
	ctx SpecContext,
	owner resource.ID,
	readable func(resource.ID) bool,
	types ...resource.Type,
) []session.TreeFile {
	GinkgoHelper()
	tree := session.NewTree(
		ctx, c.ImEx, c.Channel, c.Resource, c.db, readable, owner,
	)
	return MustSucceed(tree.Files(types...))
}

// stored returns each stored record of sharedTypes, with the fields that no file holds.
func (c core) stored(ctx SpecContext) map[resource.Type]any {
	GinkgoHelper()
	var (
		colors       []color.Named
		enumerations []enumeration.Enumeration
		scales       []scale.Scale
		styles       []text.Style
		labels       []label.Label
		symbols      []symbol.Symbol
		icds         []icd.ICD
		secrets      []secret.Secret
		certificates []certificate.Certificate
		roles        []role.Role
		policies     []policy.Policy
	)
	Expect(c.Color.NewRetrieve().Entries(&colors).Exec(ctx, c.db)).To(Succeed())
	Expect(c.Enumeration.NewRetrieve().Entries(&enumerations).Exec(ctx, c.db)).
		To(Succeed())
	Expect(c.Scale.NewRetrieve().Entries(&scales).Exec(ctx, c.db)).To(Succeed())
	Expect(c.Text.NewRetrieve().Entries(&styles).Exec(ctx, c.db)).To(Succeed())
	Expect(c.Label.NewRetrieve().Entries(&labels).Exec(ctx, c.db)).To(Succeed())
	Expect(c.Schematic.Symbol.NewRetrieve().Entries(&symbols).Exec(ctx, c.db)).
		To(Succeed())
	Expect(c.ICD.NewRetrieve().Entries(&icds).Exec(ctx, c.db)).To(Succeed())
	Expect(c.Secret.NewRetrieve().Entries(&secrets).Exec(ctx, c.db)).To(Succeed())
	Expect(c.Certificate.NewRetrieve().Entries(&certificates).Exec(ctx, c.db)).
		To(Succeed())
	Expect(c.RBAC.Role.NewRetrieve().Entries(&roles).Exec(ctx, c.db)).To(Succeed())
	Expect(c.RBAC.Policy.NewRetrieve().Entries(&policies).Exec(ctx, c.db)).
		To(Succeed())
	return map[resource.Type]any{
		resource.TypeColor:           colors,
		resource.TypeEnumeration:     enumerations,
		resource.TypeScale:           scales,
		resource.TypeTextStyle:       styles,
		resource.TypeLabel:           labels,
		resource.TypeSchematicSymbol: symbols,
		resource.TypeICD:             icds,
		resource.TypeSecret:          secrets,
		resource.TypeCertificate:     certificates,
		resource.TypeRole:            roles,
		resource.TypePolicy:          policies,
	}
}

// paths returns the paths of files.
func paths(files []session.TreeFile) []string {
	return lo.Map(files, func(f session.TreeFile, _ int) string { return f.Path })
}

// texts returns the text of each of files by its path.
func texts(files []session.TreeFile) map[string]string {
	GinkgoHelper()
	out := make(map[string]string, len(files))
	for _, f := range files {
		out[f.Path] = string(MustSucceed(json.Marshal(f.Envelope)))
	}
	return out
}

// folders makes the groups of the folders of a tree.
type folders struct {
	core
	owner resource.ID
	scope resource.Type
	// names are the names in the folder files, by the path of the folder.
	names map[string]string
	keys  map[string]*group.Key
}

// newFolders returns the folders of files, the files of the records of scope in owner.
func newFolders(
	c core,
	files []session.TreeFile,
	owner resource.ID,
	scope resource.Type,
) folders {
	d := folders{
		core:  c,
		owner: owner,
		scope: scope,
		names: make(map[string]string),
		keys:  make(map[string]*group.Key),
	}
	for _, f := range files {
		if path.Base(f.Path) == imex.FolderFilename {
			d.names[path.Dir(f.Path)] = f.Envelope.Name
		}
	}
	return d
}

// key returns the key of the group of the folder at, which it makes when it is not
// stored. It returns nil for the folder of a type, which is no group.
func (d folders) key(ctx SpecContext, at string) *group.Key {
	GinkgoHelper()
	if strings.Count(at, "/") < lo.Ternary(d.owner.IsZero(), 1, 3) {
		return nil
	}
	if key, ok := d.keys[at]; ok {
		return key
	}
	g := group.Group{Name: path.Base(at), Scope: d.scope}
	if name, ok := d.names[at]; ok {
		g.Name = name
	}
	if above := d.key(ctx, path.Dir(at)); above != nil {
		g.Parent = new(group.ResourceID(*above))
	} else if !d.owner.IsZero() {
		g.Parent = &d.owner
	}
	var stored []group.Group
	Expect(d.Group.NewRetrieve().Entries(&stored).Exec(ctx, d.db)).To(Succeed())
	same, ok := lo.Find(stored, func(s group.Group) bool {
		return s.Name == g.Name && s.Scope == g.Scope &&
			lo.FromPtr(s.Parent) == lo.FromPtr(g.Parent)
	})
	if !ok {
		same = d.createGroup(ctx, g)
	}
	d.keys[at] = &same.Key
	return &same.Key
}

// apply writes files, the files of the records of typ in owner, to c. It makes each
// folder that the path of a file names, by the name in its folder file.
func (c core) apply(
	ctx SpecContext,
	files []session.TreeFile,
	owner resource.ID,
	typ resource.Type,
) {
	GinkgoHelper()
	d := newFolders(c, files, owner, group.ScopeOf(typ))
	for _, f := range files {
		if len(f.Records) == 0 {
			continue
		}
		opts := imex.ImportOptions{
			Filename: path.Base(f.Path),
			Parent:   owner,
			Group:    d.key(ctx, path.Dir(f.Path)),
			Rack:     embeddedRack.ResourceID(),
		}
		for _, text := range c.texts(f) {
			c.write(ctx, func(tx gorp.Tx) error {
				_, err := session.ApplyImport(
					ctx,
					c.ImEx,
					c.Channel,
					c.Resource,
					c.Status,
					alamos.Instrumentation{},
					tx,
					session.File{Text: text, Tree: true, Options: opts},
					impact.ApplyOptions{},
				)
				return err
			})
		}
	}
}

// texts returns the text of each record in f.
func (c core) texts(f session.TreeFile) []string {
	GinkgoHelper()
	text := MustSucceed(json.Marshal(f.Envelope))
	var env imex.Envelope
	Expect(json.Unmarshal(text, &env)).To(Succeed())
	if format := MustSucceed(c.ImEx.Format(env)); format.List != "" {
		return MustSucceed(env.Unpack(format))
	}
	return []string{string(text)}
}

// embeddedRack is the rack of the embedded Driver of each layer.
const embeddedRack rack.Key = 65537

var _ = Describe("Tree", func() {
	var c core
	BeforeEach(func(ctx SpecContext) { c = openCore(ctx) })

	// fill creates one record of each of sharedTypes, global and in proj where the type
	// allows it, with a link of each kind.
	fill := func(ctx SpecContext, proj project.Project) {
		GinkgoHelper()
		statuses := c.createGroup(ctx, group.Group{
			Name: "Status A/B", Scope: resource.TypeColor,
		})
		alarms := c.createGroup(ctx, group.Group{
			Name:   "Alarms",
			Scope:  resource.TypeColor,
			Parent: new(proj.ResourceID()),
		})
		valves := c.createGroup(ctx, group.Group{
			Name: "Valves", Scope: resource.TypeSchematicSymbol,
		})
		open := c.createColor(ctx, "Open", &statuses.Key, nil)
		trip := c.createColor(ctx, "Trip", &alarms.Key, &proj.Key)
		c.createColor(ctx, "Warm", &alarms.Key, &proj.Key)
		pair := []enumeration.Enumeration{
			{Name: "Vent", Entries: []enumeration.Entry{{
				Key:   "open",
				Value: 1,
				Name:  "Open",
				Color: &color.Ref{Variant: color.NamedRef{Key: open.Key}},
			}}},
			{Name: "Chiller", Project: &proj.Key, Entries: []enumeration.Entry{{
				Key:   "trip",
				Value: 2,
				Name:  "Tripped",
				Color: &color.Ref{Variant: color.NamedRef{Key: trip.Key}},
			}}},
		}
		c.createSecret(ctx, "PLC password", "hunter2")
		pem, key := certtestutil.NewPair()
		c.write(ctx, func(tx gorp.Tx) error {
			if err := c.Enumeration.NewWriter(tx).CreateMany(ctx, pair); err != nil {
				return err
			}
			if err := c.Scale.NewWriter(tx).CreateMany(ctx, []scale.Scale{
				{
					Name:       "TC-12",
					ScaledUnit: "K",
					Curve: curve.Curve{Variant: curve.PolynomialCurve{
						Coeffs: []curve.Coefficient{273.15, 1},
					}},
				},
				{
					Name:         "PT-104",
					RawUnit:      "V",
					ScaledUnit:   "psi",
					Curve:        curve.Curve{Variant: curve.LinearCurve{Slope: 125}},
					SerialNumber: "88213",
					Calibrated:   new(telem.TimeStamp(20454 * telem.Day)),
					Project:      &proj.Key,
				},
			}); err != nil {
				return err
			}
			if err := c.Text.NewWriter(tx).CreateMany(ctx, []text.Style{
				{
					Name:   "Banner",
					Size:   24,
					Weight: 700,
					Color:  &color.Ref{Variant: color.NamedRef{Key: open.Key}},
				},
				{
					Name:    "Caption",
					Size:    10,
					Weight:  400,
					Color:   &color.Ref{Variant: color.NamedRef{Key: trip.Key}},
					Project: &proj.Key,
				},
			}); err != nil {
				return err
			}
			if err := c.Label.NewWriter(tx).Create(ctx, &label.Label{
				Name:  "Critical",
				Color: color.Ref{Variant: color.NamedRef{Key: open.Key}},
			}); err != nil {
				return err
			}
			if err := c.Schematic.Symbol.NewWriter(tx).Create(ctx, new(
				defaults.Fill(symbol.Symbol{
					Name:  "Ball valve",
					Group: &valves.Key,
					Data: symbol.Spec{
						Drawing: symbol.Drawing{Variant: symbol.SVGDrawing{
							Markup: `<svg xmlns="http://www.w3.org/2000/svg"/>`,
						}},
						Parts:        []symbol.Part{},
						Handles:      []symbol.Handle{},
						Commands:     []symbol.Command{},
						Looks:        []symbol.Look{},
						Interactions: []symbol.Interaction{},
						States: []symbol.State{{Variant: symbol.EnumerationState{
							Key:         "active",
							Name:        "Active",
							Enumeration: &pair[0].Key,
							Match: symbol.Matcher{
								Variant: symbol.ExactMatcher{},
							},
						}}},
					},
				}),
			)); err != nil {
				return err
			}
			if err := c.ICD.NewWriter(tx).Create(ctx, &icd.ICD{
				Name:    "Pump controller",
				Project: &proj.Key,
				Messages: []icd.Message{{
					Name:    "state",
					Replies: []icd.MessageKey{},
					Payload: icd.Payload{Variant: icd.JSONPayload{
						Fields: []icd.JSONField{{Variant: icd.FloatJSONField{
							JSONBaseField: icd.JSONBaseField{
								Name: "state", Scale: 1, Pointer: "/state",
							},
							States: &icd.States{
								Enumeration: pair[1].Key, Words: []icd.Word{},
							},
						}}},
					}},
				}},
			}); err != nil {
				return err
			}
			if err := c.Secret.NewWriter(tx).Create(
				ctx,
				&secret.Secret{Variant: secret.FileSecret{
					Base:     secret.Base{Name: "Client key"},
					Filename: "key.pem",
					Rack:     embeddedRack,
				}},
				nil,
			); err != nil {
				return err
			}
			plant := certificate.Certificate{Variant: certificate.StoredCertificate{
				Base: certificate.Base{Name: "Plant"}, Pem: pem,
			}}
			if err := c.Certificate.NewWriter(tx).
				Create(ctx, &plant, []byte(key)); err != nil {
				return err
			}
			lead := role.Role{Name: "Shift lead", Description: "Runs a shift"}
			if err := c.RBAC.Role.NewWriter(tx, false).Create(ctx, &lead); err != nil {
				return err
			}
			return c.RBAC.Policy.NewWriter(tx, false).Create(ctx, &policy.Policy{
				Name: "Edit pumps",
				Role: lead.Key,
				Objects: []resource.ID{
					{Type: resource.TypeLabel},
					enumeration.ResourceID(pair[0].Key),
					enumeration.ResourceID(pair[1].Key),
					proj.ResourceID(),
				},
				Actions: []access.Action{access.ActionRetrieve},
			})
		})
	}

	It("Should give each record a file in the folder of its type and group", func(
		ctx SpecContext,
	) {
		proj := c.createProject(ctx, "Fridge")
		fill(ctx, proj)
		files := c.files(ctx, resource.ID{}, nil, sharedTypes...)
		Expect(paths(files)).To(ConsistOf(
			"certificates/plant.json",
			"colors/series/colors.json",
			"colors/series/folder.json",
			"colors/status a_b/colors.json",
			"colors/status a_b/folder.json",
			"enumerations/light.json",
			"enumerations/line contents.json",
			"enumerations/normally open valve.json",
			"enumerations/pump.json",
			"enumerations/switch.json",
			"enumerations/valve.json",
			"enumerations/vent.json",
			"labels/critical.json",
			"policies/edit pumps.json",
			"roles/shift lead.json",
			"scales/tc-12.json",
			"secrets/client key.json",
			"secrets/plant private key.json",
			"secrets/plc password.json",
			"symbols/valves/ball valve.json",
			"symbols/valves/folder.json",
			"text-styles/banner.json",
			"text-styles/heading.json",
			"text-styles/label.json",
			"text-styles/note.json",
			"text-styles/readout.json",
			"text-styles/title.json",
		))
		Expect(slices.IsSorted(paths(files))).To(BeTrue())
		Expect(paths(c.files(ctx, proj.ResourceID(), nil, sharedTypes...))).
			To(Equal([]string{
				"projects/fridge/colors/alarms/colors.json",
				"projects/fridge/colors/alarms/folder.json",
				"projects/fridge/enumerations/chiller.json",
				"projects/fridge/icds/pump controller.json",
				"projects/fridge/scales/pt-104.json",
				"projects/fridge/text-styles/caption.json",
			}))
	})

	It("Should name each linked record by its path and hold no key or value", func(
		ctx SpecContext,
	) {
		proj := c.createProject(ctx, "Fridge")
		fill(ctx, proj)
		wide := texts(c.files(ctx, resource.ID{}, nil, sharedTypes...))
		own := texts(c.files(ctx, proj.ResourceID(), nil, sharedTypes...))
		Expect(wide["labels/critical.json"]).To(MatchJSON(`{
			"version":2,"type":"label","name":"Critical",
			"color":{"type":"named","key":"Status A/B.Open"}
		}`))
		Expect(wide["policies/edit pumps.json"]).To(MatchJSON(`{
			"version":3,"type":"policy","name":"Edit pumps","role":"Shift lead",
			"objects":[
				{"type":"label","key":""},
				{"type":"enumeration","key":"Vent"},
				{"type":"enumeration","project":"Fridge","key":"Chiller"},
				{"type":"project","key":"Fridge"}
			],
			"actions":["retrieve"]
		}`))
		Expect(own["projects/fridge/scales/pt-104.json"]).To(MatchJSON(`{
			"version":0,"type":"scale","name":"PT-104",
			"raw_unit":"V","scaled_unit":"psi",
			"curve":{"type":"linear","slope":125,"offset":0},
			"serial_number":"88213","calibrated":"2026-01-01"
		}`))
		Expect(wide["text-styles/banner.json"]).To(MatchJSON(`{
			"version":0,"type":"text_style","name":"Banner",
			"size":24,"weight":700,
			"color":{"type":"named","key":"Status A/B.Open"}
		}`))
		Expect(wide["text-styles/title.json"]).To(MatchJSON(`{
			"version":0,"type":"text_style","name":"Title","builtin":"Title",
			"size":27,"weight":600
		}`))
		Expect(own["projects/fridge/text-styles/caption.json"]).
			To(ContainSubstring(`"key":"Alarms.Trip"`))
		Expect(wide["symbols/valves/ball valve.json"]).
			To(ContainSubstring(`"enumeration":"Vent"`))
		Expect(wide["certificates/plant.json"]).
			To(ContainSubstring(`"private_key":"Plant private key"`))
		Expect(own["projects/fridge/icds/pump controller.json"]).To(SatisfyAll(
			ContainSubstring(`"states":{"enumeration":"Chiller"`),
			Not(ContainSubstring("enumerations")),
		))
		Expect(own["projects/fridge/enumerations/chiller.json"]).
			To(ContainSubstring(`"key":"Alarms.Trip"`))
		for at, text := range lo.Assign(wide, own) {
			Expect(text).ToNot(ContainSubstring("PRIVATE KEY"), at)
			Expect(text).ToNot(ContainSubstring("hunter2"), at)
		}
	})

	It("Should give the same bytes after an apply to an empty Core", func(
		ctx SpecContext,
	) {
		proj := c.createProject(ctx, "Fridge")
		fill(ctx, proj)
		var stored []secret.Secret
		Expect(c.Secret.NewRetrieve().Entries(&stored).Exec(ctx, c.db)).To(Succeed())
		next := openCore(ctx)
		// A file holds no value, so a person makes each stored secret first.
		for _, s := range stored {
			if _, ok := s.Variant.(secret.StoredSecret); !ok {
				continue
			}
			values := MustSucceed(c.Secret.Reveal(ctx, c.db, s.Base().Key))
			next.createSecret(ctx, s.Base().Name, string(values[s.Base().Key]))
		}
		nextProj := next.createProject(ctx, "Fridge")
		// The global policy names records of the project, so it goes last.
		for _, typ := range sharedTypes {
			next.apply(ctx, c.files(ctx, resource.ID{}, nil, typ), resource.ID{}, typ)
			next.apply(ctx, c.files(ctx, proj.ResourceID(), nil, typ),
				nextProj.ResourceID(), typ)
		}
		Expect(texts(next.files(ctx, resource.ID{}, nil, sharedTypes...))).
			To(Equal(texts(c.files(ctx, resource.ID{}, nil, sharedTypes...))))
		Expect(texts(next.files(ctx, nextProj.ResourceID(), nil, sharedTypes...))).
			To(Equal(texts(c.files(ctx, proj.ResourceID(), nil, sharedTypes...))))
	})

	It("Should change nothing when the files of a Core go back to it", func(
		ctx SpecContext,
	) {
		proj := c.createProject(ctx, "Stand 3")
		fill(ctx, proj)
		before := c.stored(ctx)
		for _, typ := range sharedTypes {
			for _, owner := range []resource.ID{{}, proj.ResourceID()} {
				c.apply(ctx, c.files(ctx, owner, nil, typ), owner, typ)
			}
		}
		after := c.stored(ctx)
		for typ, records := range before {
			Expect(after[typ]).To(Equal(records), string(typ))
		}
	})

	It("Should find a built-in color that a person renamed", func(ctx SpecContext) {
		builtin := color.Builtins()[0]
		c.write(ctx, func(tx gorp.Tx) error {
			_, err := c.Color.NewWriter(tx).Apply(ctx, builtin.Key, color.NewSetAction(
				color.SetPayload{Path: []string{"name"}, Value: "House red"},
			))
			return err
		})
		files := c.files(ctx, resource.ID{}, nil, resource.TypeColor)
		Expect(texts(files)["colors/series/colors.json"]).To(ContainSubstring(
			`{"name":"House red","builtin":"Series 1"`,
		))
		next := openCore(ctx)
		next.apply(ctx, files, resource.ID{}, resource.TypeColor)
		var got color.Named
		Expect(next.Color.NewRetrieve().
			Where(color.MatchKeys(builtin.Key)).
			Entry(&got).
			Exec(ctx, next.db)).To(Succeed())
		Expect(got.Name).To(Equal("House red"))
		Expect(next.Color.NewRetrieve().Count(ctx, next.db)).
			To(Equal(len(color.Builtins())))
	})

	It("Should find a built-in text style that a person renamed", func(
		ctx SpecContext,
	) {
		builtin := text.Builtins()[0]
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Text.NewWriter(tx).Apply(ctx, builtin.Key, text.NewSetAction(
				text.SetPayload{Path: []string{"name"}, Value: "Banner"},
			))
		})
		files := c.files(ctx, resource.ID{}, nil, resource.TypeTextStyle)
		Expect(texts(files)["text-styles/banner.json"]).To(SatisfyAll(
			ContainSubstring(`"name":"Banner"`),
			ContainSubstring(`"builtin":"Title"`),
		))
		next := openCore(ctx)
		next.apply(ctx, files, resource.ID{}, resource.TypeTextStyle)
		var got text.Style
		Expect(next.Text.NewRetrieve().
			Where(text.MatchKeys(builtin.Key)).
			Entry(&got).
			Exec(ctx, next.db)).To(Succeed())
		Expect(got.Name).To(Equal("Banner"))
		Expect(next.Text.NewRetrieve().Count(ctx, next.db)).
			To(Equal(len(text.Builtins())))
	})

	It("Should leave out and list each object that no path can name", func(
		ctx SpecContext,
	) {
		lead := role.Role{Name: "Shift lead"}
		pol := policy.Policy{
			Name: "Use the rack",
			Objects: []resource.ID{
				embeddedRack.ResourceID(),
				{Type: resource.TypeLabel},
			},
			Actions: []access.Action{access.ActionRetrieve},
		}
		c.write(ctx, func(tx gorp.Tx) error {
			if err := c.RBAC.Role.NewWriter(tx, false).Create(ctx, &lead); err != nil {
				return err
			}
			pol.Role = lead.Key
			return c.RBAC.Policy.NewWriter(tx, false).Create(ctx, &pol)
		})
		files := c.files(ctx, resource.ID{}, nil, resource.TypePolicy)
		Expect(files).To(HaveLen(1))
		Expect(files[0].Unnamed).To(Equal([]session.Unnamed{{
			Record: policy.ResourceID(pol.Key),
			Path:   []string{"objects", "0"},
			Target: embeddedRack.ResourceID(),
			Name:   "Node 1 Embedded Driver",
		}}))
		Expect(texts(files)["policies/use the rack.json"]).
			To(ContainSubstring(`"objects":[{"type":"label","key":""}]`))

		By("Keeping the object on an apply")
		c.apply(ctx, files, resource.ID{}, resource.TypePolicy)
		var got policy.Policy
		Expect(c.RBAC.Policy.NewRetrieve().
			Where(policy.MatchKeys(pol.Key)).
			Entry(&got).
			Exec(ctx, c.db)).To(Succeed())
		Expect(got.Objects).To(ConsistOf(pol.Objects))
	})

	DescribeTable("Should list a link to no record with no name", func(
		ctx SpecContext,
		target resource.ID,
	) {
		lead := role.Role{Name: "Shift lead"}
		c.write(ctx, func(tx gorp.Tx) error {
			if err := c.RBAC.Role.NewWriter(tx, false).Create(ctx, &lead); err != nil {
				return err
			}
			return c.RBAC.Policy.NewWriter(tx, false).Create(ctx, &policy.Policy{
				Name:    "Read the plot",
				Role:    lead.Key,
				Objects: []resource.ID{target},
				Actions: []access.Action{access.ActionRetrieve},
			})
		})
		files := c.files(ctx, resource.ID{}, nil, resource.TypePolicy)
		Expect(files).To(HaveLen(1))
		Expect(files[0].Unnamed).To(ConsistOf(SatisfyAll(
			HaveField("Target", target), HaveField("Name", ""),
		)))
	},
		Entry("when the record is gone", lineplot.ResourceID(uuid.New())),
		Entry("when no record can have the key", resource.ID{
			Type: resource.TypeRange, Key: "no key",
		}),
	)

	It("Should not name a record that the subject cannot read", func(ctx SpecContext) {
		open := c.createColor(ctx, "Open", nil, nil)
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Label.NewWriter(tx).Create(ctx, &label.Label{
				Name:  "Critical",
				Color: color.Ref{Variant: color.NamedRef{Key: open.Key}},
			})
		})
		files := c.files(ctx, resource.ID{}, func(id resource.ID) bool {
			return id.Type != resource.TypeColor
		}, resource.TypeLabel)
		Expect(files).To(HaveLen(1))
		Expect(files[0].Unnamed).To(ConsistOf(
			SatisfyAll(
				HaveField("Target", color.ResourceID(open.Key)), HaveField("Name", ""),
			),
		))
	})

	It("Should have no file for a built-in role or its policies", func(
		ctx SpecContext,
	) {
		Expect(
			c.files(ctx, resource.ID{}, nil, resource.TypeRole, resource.TypePolicy),
		).To(BeEmpty())
	})

	It("Should have a folder for each type of record that has an owner", func(
		ctx SpecContext,
	) {
		owned := make(set.Set[resource.Type])
		for _, table := range c.db.ReferencedTables() {
			for _, ref := range c.db.References(table) {
				t := resource.Type(ref.ID.Table)
				if ref.Owner && c.Resource.Provides(t) {
					owned.Add(t)
				}
			}
		}
		tree := session.NewTree(
			ctx, c.ImEx, c.Channel, c.Resource, c.db, nil, resource.ID{},
		)
		without := lo.Filter(owned.Slice(), func(t resource.Type, _ int) bool {
			_, err := tree.Files(t)
			if err == nil {
				return false
			}
			Expect(err).To(MatchError(ContainSubstring("a tree has no folder")))
			return true
		})
		Expect(without).To(ConsistOf(
			// The file of a channel holds its calculation, a directory is a folder of
			// the Arc files, and Git holds the commits.
			resource.TypeCalculation,
			resource.TypeArcFolder,
			resource.TypeCommit,
		))
	})

	It("Should refuse a type that has no folder", func(ctx SpecContext) {
		tree := session.NewTree(
			ctx, c.ImEx, c.Channel, c.Resource, c.db, nil, resource.ID{},
		)
		Expect(tree.Files(resource.TypeRack)).Error().
			To(MatchError(ContainSubstring("no folder for records of type")))
	})

	It("Should return not found for a project that does not exist", func(
		ctx SpecContext,
	) {
		tree := session.NewTree(
			ctx, c.ImEx, c.Channel, c.Resource, c.db, nil,
			project.ResourceID(uuid.New()),
		)
		Expect(tree.Files(resource.TypeColor)).Error().
			To(MatchError(query.ErrNotFound))
	})

	It("Should refuse a built-in that the Core does not ship", func(ctx SpecContext) {
		Expect(session.PlanImport(
			ctx, c.ImEx, c.Channel, c.Resource, c.db, session.File{
				Text: `{"version":1,"type":"enumeration","name":"Gate",` +
					`"builtin":"Gate","entries":[]}`,
				Tree: true,
			}, impact.PlanOptions{},
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				`builtin: this Core has no built-in enumeration "Gate"`,
			)),
		))
	})

	DescribeTable("Should refuse an object of a policy file",
		func(ctx SpecContext, object, message string) {
			c.write(ctx, func(tx gorp.Tx) error {
				return c.RBAC.Role.NewWriter(tx, false).
					Create(ctx, &role.Role{Name: "Shift lead"})
			})
			Expect(session.PlanImport(
				ctx, c.ImEx, c.Channel, c.Resource, c.db, session.File{
					Text: `{"version":3,"type":"policy","name":"Read",` +
						`"role":"Shift lead","actions":["retrieve"],` +
						`"objects":[` + object + `]}`,
					Tree: true,
				}, impact.PlanOptions{},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry("that no record has", `{"type":"label","key":"Critical"}`,
			`no label is at "Critical" outside every project`),
		Entry("in a project that does not exist",
			`{"type":"icd","project":"Fridge","key":"Pump"}`,
			`no project is named "Fridge"`),
		Entry("of a type that is not in a tree", `{"type":"rack","key":"Rack 1"}`,
			`no file can name a record of type "rack"`),
		Entry("of a retention rule", `{"type":"retention_rule","key":"Fridge"}`,
			`no file can name a record of type "retention_rule"`),
		Entry("with no key", `{"type":"label"}`, "objects.0.key"),
	)
})
