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
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// createChannel creates a channel with name in the folder in. It stores its samples
// unless calc, its calculation, is set.
func (c core) createChannel(
	ctx SpecContext,
	name string,
	dataType telem.DataType,
	in group.Group,
	owner *project.Key,
	calc *calculation.Calculation,
) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{
		Name:        name,
		DataType:    dataType,
		Virtual:     calc != nil,
		Description: "Channel " + name,
		Group:       &in.Key,
		Project:     owner,
	}
	c.write(ctx, func(tx gorp.Tx) error {
		if err := c.Channel.NewWriter(tx).Create(ctx, &ch); err != nil || calc == nil {
			return err
		}
		calc.Output = ch.Key()
		return c.Calculation.NewWriter(tx).Create(ctx, calc)
	})
	return ch
}

// applyChannels writes the channels in files, the files of owner, to c, and then each
// calculation of calculated, the names of their outputs, in that order.
func (c core) applyChannels(
	ctx SpecContext,
	files []session.TreeFile,
	owner resource.ID,
	calculated ...string,
) {
	GinkgoHelper()
	type entry struct {
		text string
		opts imex.ImportOptions
	}
	var (
		channels     []entry
		calculations = make(map[string]entry)
		d            = newFolders(c, files, owner, resource.TypeChannel)
	)
	for _, f := range files {
		if len(f.Records) == 0 {
			continue
		}
		opts := imex.ImportOptions{
			Filename: path.Base(f.Path),
			Parent:   owner,
			Group:    d.key(ctx, path.Dir(f.Path)),
		}
		for _, text := range c.texts(f) {
			var env imex.Envelope
			Expect(json.Unmarshal([]byte(text), &env)).To(Succeed())
			if env.Type == string(resource.TypeCalculation) {
				calculations[env.Name] = entry{text: text, opts: opts}
			} else {
				channels = append(channels, entry{text: text, opts: opts})
			}
		}
	}
	Expect(lo.Keys(calculations)).To(ConsistOf(calculated))
	c.write(ctx, func(tx gorp.Tx) error {
		for _, e := range slices.Concat(channels, lo.Map(
			calculated,
			func(name string, _ int) entry { return calculations[name] },
		)) {
			if _, err := session.ApplyImport(
				ctx,
				c.ImEx,
				c.Channel,
				c.Resource,
				c.Status,
				alamos.Instrumentation{},
				tx,
				session.File{Text: e.text, Tree: true, Options: e.opts},
				impact.ApplyOptions{},
			); err != nil {
				return err
			}
		}
		return nil
	})
}

var _ = Describe("Tree of channels", func() {
	var (
		c     core
		stand project.Project
	)
	BeforeEach(func(ctx SpecContext) {
		c = openCore(ctx)
		stand = c.createProject(ctx, "stand_3")
	})

	// fill creates global channels and channels of stand. pt_avg is a calculation, and
	// drop reads it as its primary.
	fill := func(ctx SpecContext) {
		GinkgoHelper()
		folder := func(name string, parent *resource.ID) group.Group {
			GinkgoHelper()
			return c.createGroup(ctx, group.Group{
				Name: name, Scope: resource.TypeChannel, Parent: parent,
			})
		}
		site := folder("Site", nil)
		power := folder("power", new(site.ResourceID()))
		c.createChannel(ctx, "meter_01_kw", telem.Float32T, power, nil, nil)
		c.createChannel(ctx, "power_max", telem.Float32T, power, nil,
			&calculation.Calculation{
				Expression: "return Site.power.meter_01_kw",
				Operations: []calculation.Operation{{Variant: calculation.MaxOperation{
					Window: calculation.Window{Duration: new(telem.Second)},
				}}},
			})
		pressure := folder("pressure", new(stand.ResourceID()))
		daq := folder("daq", new(stand.ResourceID()))
		start := c.createChannel(
			ctx, "start", telem.BooleanT, daq, &stand.Key, nil,
		)
		c.createChannel(ctx, "pt_02", telem.Float32T, pressure, &stand.Key, nil)
		c.createChannel(ctx, "pt_01", telem.Float32T, pressure, &stand.Key, nil)
		avg := c.createChannel(ctx, "pt_avg", telem.Float32T, pressure, &stand.Key,
			&calculation.Calculation{
				Expression: "return (pressure.pt_01 + pressure.pt_02) / 2",
				Operations: []calculation.Operation{{Variant: calculation.AvgOperation{
					Window: calculation.Window{Reset: new(start.Key())},
				}}},
			})
		c.createChannel(ctx, "drop", telem.Float32T, pressure, &stand.Key,
			&calculation.Calculation{
				Expression: "return Site.power.meter_01_kw - pressure.pt_avg",
				Primary:    new(avg.Key()),
			})
	}
	global := func(ctx SpecContext, c core) []session.TreeFile {
		GinkgoHelper()
		return c.files(ctx, resource.ID{}, nil, resource.TypeChannel)
	}
	own := func(ctx SpecContext, c core, p project.Project) []session.TreeFile {
		GinkgoHelper()
		return c.files(ctx, p.ResourceID(), nil, resource.TypeChannel)
	}
	stored := func(
		ctx SpecContext,
	) (channels []channel.Channel, calculations []calculation.Calculation) {
		GinkgoHelper()
		Expect(c.Channel.NewRetrieve().Entries(&channels).Exec(ctx, c.db)).
			To(Succeed())
		Expect(c.Calculation.NewRetrieve().Entries(&calculations).Exec(ctx, c.db)).
			To(Succeed())
		return channels, calculations
	}

	Context("in a copy of the project", func() {
		// copyTo makes the project of files on to.
		copyTo := func(
			ctx SpecContext, to core, files map[string]string,
		) (session.Copy, error) {
			copier := copierOf(to)
			read, err := copier.ReadProject(ctx, files, nil)
			if err != nil {
				return session.Copy{}, err
			}
			var made session.Copy
			err = to.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				made, err = copier.CreateProject(
					ctx, tx, read, session.CopyOptions{RenameIfTaken: true},
				)
				return err
			})
			return made, err
		}
		exported := func(
			ctx SpecContext, on core, key project.Key,
		) map[string]string {
			GinkgoHelper()
			files, _ := MustSucceed2(copierOf(on).Export(ctx, on.db, key, nil))
			return contents(files)
		}
		// createSite makes the global channel that the calculations of stand read.
		createSite := func(ctx SpecContext, on core) {
			GinkgoHelper()
			site := on.createGroup(ctx, group.Group{
				Name: "Site", Scope: resource.TypeChannel,
			})
			power := on.createGroup(ctx, group.Group{
				Name:   "power",
				Scope:  resource.TypeChannel,
				Parent: new(site.ResourceID()),
			})
			on.createChannel(ctx, "meter_01_kw", telem.Float32T, power, nil, nil)
		}
		const pressure = "projects/stand_3/channels/pressure/channels.json"

		It("Should make each channel and calculation, and link the views to them", func(
			ctx SpecContext,
		) {
			fill(ctx)
			channels, _ := stored(ctx)
			drop := MustBeOK(lo.Find(
				channels,
				func(ch channel.Channel) bool { return ch.Name == "drop" },
			))
			l := defaults.Fill(log.Log{
				Name:    "Events",
				Project: &stand.Key,
				Channels: []log.ChannelEntry{
					defaults.Fill(log.ChannelEntry{Channel: drop.Key()}),
				},
			})
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Log.NewWriter(tx).Create(ctx, &l)
			})
			files := exported(ctx, c, stand.Key)
			Expect(files).To(HaveKeyWithValue(
				"projects/stand_3/logs/events.json",
				ContainSubstring(`"pressure.drop"`),
			))
			next := openCore(ctx)
			createSite(ctx, next)
			made := MustSucceed(copyTo(ctx, next, files))
			Expect(made.Unmatched).To(BeEmpty())
			Expect(exported(ctx, next, made.Project.Key)).To(Equal(files))
		})

		It("Should make a second project on the same Core with channels of its own",
			func(ctx SpecContext) {
				fill(ctx)
				made := MustSucceed(copyTo(ctx, c, exported(ctx, c, stand.Key)))
				channels, _ := stored(ctx)
				names := func(owner project.Key) []string {
					return lo.FilterMap(
						channels,
						func(ch channel.Channel, _ int) (string, bool) {
							return ch.Name, ch.Project != nil && *ch.Project == owner
						},
					)
				}
				Expect(names(made.Project.Key)).To(ConsistOf(
					"start", "pt_01", "pt_02", "pt_avg", "drop",
				))
				Expect(names(stand.Key)).To(ConsistOf(names(made.Project.Key)))
			})

		// A raw key is what an export writes for a channel that its person cannot see.
		It(
			"Should list the reset channels that the files hold by key, and refuse them "+
				"on a new Core",
			func(ctx SpecContext) {
				on := openCoreOn(ctx, testutil.NewUpgradedNode(ctx))
				owner := on.createProject(ctx, "stand_4")
				site := on.createGroup(ctx, group.Group{
					Name: "Site", Scope: resource.TypeChannel,
				})
				resets := make(map[string]channel.Channel)
				for _, name := range []string{"left", "right"} {
					resets[name] = on.createChannel(
						ctx, name+"_reset", telem.BooleanT, site, nil, nil,
					)
					folder := on.createGroup(ctx, group.Group{
						Name:   name,
						Scope:  resource.TypeChannel,
						Parent: new(owner.ResourceID()),
					})
					on.createChannel(
						ctx, "raw", telem.Float32T, folder, &owner.Key, nil,
					)
					on.createChannel(ctx, "peak", telem.Float32T, folder, &owner.Key,
						&calculation.Calculation{
							Expression: "return " + name + ".raw",
							Operations: []calculation.Operation{{
								Variant: calculation.MaxOperation{
									Window: calculation.Window{
										Reset: new(resets[name].Key()),
									},
								},
							}},
						})
				}
				files := exported(ctx, on, owner.Key)
				links := make([]session.KeyLink, 0, len(resets))
				for name, reset := range resets {
					at := "projects/stand_4/channels/" + name + "/channels.json"
					byPath := fmt.Sprintf("%q", "Site."+name+"_reset")
					Expect(files).To(HaveKeyWithValue(at, ContainSubstring(byPath)))
					files[at] = strings.Replace(
						files[at],
						byPath,
						strconv.FormatUint(uint64(reset.Key()), 10),
						1,
					)
					links = append(links, session.KeyLink{
						File: at, Key: reset.Key(), Path: "Site." + name + "_reset",
					})
				}
				Expect(
					MustSucceed(copyTo(ctx, on, files)).KeyLinks,
				).To(ConsistOf(links))
				Expect(copyTo(ctx, openCore(ctx), files)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"left/channels.json: channels.0.calculation.operations.0.reset",
					)),
				))
			},
		)

		It("Should refuse a global channel that is not on the Core", func(
			ctx SpecContext,
		) {
			fill(ctx)
			Expect(copyTo(ctx, openCore(ctx), exported(ctx, c, stand.Key))).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						pressure+": channels.0.calculation.units.0.channel: no channel is at",
					)),
					MatchError(ContainSubstring("Site.power.meter_01_kw")),
				))
		})

		DescribeTable("Should name the field of an entry that is wrong",
			func(ctx SpecContext, from, to, at string) {
				fill(ctx)
				files := exported(ctx, c, stand.Key)
				Expect(files[pressure]).To(ContainSubstring(from))
				files[pressure] = strings.Replace(files[pressure], from, to, 1)
				next := openCore(ctx)
				createSite(ctx, next)
				Expect(copyTo(ctx, next, files)).Error().To(
					MatchError(ContainSubstring(pressure + ": " + at)),
				)
			},
			Entry(
				"a data type that its expression does not give",
				`"float32"`, `"float64"`, "channels.0.data_type",
			),
			Entry(
				"an expression that is no text",
				`"return Site.power.meter_01_kw - pressure.pt_avg"`, "5",
				"channels.0.calculation",
			),
		)

		It("Should refuse a folder whose name a global one holds, since text names it",
			func(ctx SpecContext) {
				fill(ctx)
				next := openCore(ctx)
				createSite(ctx, next)
				next.createGroup(ctx, group.Group{
					Name: "pressure", Scope: resource.TypeChannel,
				})
				Expect(copyTo(ctx, next, exported(ctx, c, stand.Key))).Error().
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(
							"a group named pressure already exists in Global",
						)),
					))
			})

		It("Should refuse a file with a global channel", func(ctx SpecContext) {
			files := exported(ctx, c, stand.Key)
			files["channels/channels.json"] = `{"version":3,"type":"channel",` +
				`"channels":[{"name":"pt_01","data_type":"float32","virtual":true}]}`
			Expect(copyTo(ctx, c, files)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("channels/channels.json")),
			))
		})
	})

	It("Should leave out the channels that the Core keeps", func(ctx SpecContext) {
		channels, calculations := stored(ctx)
		Expect(channels).To(ContainElement(
			HaveField("Name", "sy_node_1_metrics_cpu_percentage"),
		))
		Expect(channels).To(ContainElement(HaveField("Name", "sy_channel_set")))
		Expect(calculations).ToNot(BeEmpty())
		Expect(global(ctx, c)).To(BeEmpty())
	})

	It("Should write one file for each folder that holds channels", func(
		ctx SpecContext,
	) {
		fill(ctx)
		Expect(paths(global(ctx, c))).To(Equal([]string{
			"channels/site/folder.json",
			"channels/site/power/channels.json",
		}))
		Expect(paths(own(ctx, c, stand))).To(Equal([]string{
			"projects/stand_3/channels/daq/channels.json",
			"projects/stand_3/channels/pressure/channels.json",
		}))
	})

	It("Should hold a calculation in the entry of its output", func(ctx SpecContext) {
		fill(ctx)
		files := own(ctx, c, stand)
		Expect(texts(files)["projects/stand_3/channels/pressure/channels.json"]).
			To(MatchJSON(`{
				"version": 3,
				"type": "channel",
				"calculation_version": 0,
				"channels": [
					{
						"name": "drop",
						"data_type": "float32",
						"virtual": true,
						"description": "Channel drop",
						"unit": "",
						"calculation": {
							"expression": "return Site.power.meter_01_kw - pressure.pt_avg",
							"operations": [],
							"primary": "pressure.pt_avg",
							"units": [
								{"channel": "Site.power.meter_01_kw", "unit": ""},
								{"channel": "pressure.pt_avg", "unit": ""}
							]
						}
					},
					{
						"name": "pt_01",
						"data_type": "float32",
						"virtual": false,
						"description": "Channel pt_01",
						"unit": ""
					},
					{
						"name": "pt_02",
						"data_type": "float32",
						"virtual": false,
						"description": "Channel pt_02",
						"unit": ""
					},
					{
						"name": "pt_avg",
						"data_type": "float32",
						"virtual": true,
						"description": "Channel pt_avg",
						"unit": "",
						"calculation": {
							"expression": "return (pressure.pt_01 + pressure.pt_02) / 2",
							"operations": [{"type": "avg", "reset": "daq.start"}],
							"units": [
								{"channel": "pressure.pt_01", "unit": ""},
								{"channel": "pressure.pt_02", "unit": ""}
							]
						}
					}
				]
			}`))
		Expect(texts(files)["projects/stand_3/channels/daq/channels.json"]).
			ToNot(ContainSubstring("calculation"))
	})

	It("Should list a calculation with the records of its file", func(ctx SpecContext) {
		fill(ctx)
		files := global(ctx, c)
		channels, calculations := stored(ctx)
		id := func(name string) resource.ID {
			GinkgoHelper()
			return MustBeOK(lo.Find(channels, func(ch channel.Channel) bool {
				return ch.Name == name
			})).ResourceID()
		}
		maximum := MustBeOK(lo.Find(calculations, func(k calculation.Calculation) bool {
			return channel.ResourceID(k.Output) == id("power_max")
		}))
		Expect(files[1].Records).To(Equal([]resource.ID{
			id("meter_01_kw"), id("power_max"), maximum.ResourceID(),
		}))
	})

	It("Should give the same bytes after an apply to an empty Core", func(
		ctx SpecContext,
	) {
		fill(ctx)
		next := openCore(ctx)
		nextStand := next.createProject(ctx, "stand_3")
		next.applyChannels(ctx, global(ctx, c), resource.ID{}, "power_max")
		next.applyChannels(
			ctx, own(ctx, c, stand), nextStand.ResourceID(), "pt_avg", "drop",
		)
		Expect(texts(global(ctx, next))).To(Equal(texts(global(ctx, c))))
		Expect(texts(own(ctx, next, nextStand))).To(Equal(texts(own(ctx, c, stand))))
	})

	It("Should change nothing when the files of a Core go back to it", func(
		ctx SpecContext,
	) {
		fill(ctx)
		channels, calculations := stored(ctx)
		c.applyChannels(ctx, global(ctx, c), resource.ID{}, "power_max")
		c.applyChannels(
			ctx, own(ctx, c, stand), stand.ResourceID(), "pt_avg", "drop",
		)
		channelsAfter, calculationsAfter := stored(ctx)
		Expect(channelsAfter).To(Equal(channels))
		Expect(calculationsAfter).To(Equal(calculations))
	})
})
