// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bundle_test

import (
	"encoding/json/v2"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/project/bundle"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/notation"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// createFolderChannel creates a channel named name in a new channel folder named
// folder, and returns its key.
func createFolderChannel(ctx SpecContext, folder, name string) channel.Key {
	GinkgoHelper()
	var key channel.Key
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		g := group.Group{Name: folder, Scope: resource.TypeChannel}
		if err := groupSvc.NewWriter(tx).Create(ctx, &g); err != nil {
			return err
		}
		ch := channel.Channel{
			Name:     name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    new(g.Key),
		}
		if err := channelSvc.NewWriter(tx).Create(ctx, &ch); err != nil {
			return err
		}
		key = ch.Key()
		return nil
	})).To(Succeed())
	return key
}

// createLinkedLog creates a log in proj with an entry for key, and returns its ID.
func createLinkedLog(
	ctx SpecContext,
	proj project.Key,
	key channel.Key,
) resource.ID {
	GinkgoHelper()
	l := defaults.Fill(log.Log{Project: &proj, Name: "Pressures"})
	l.Channels = []log.ChannelEntry{defaults.Fill(log.ChannelEntry{
		Channel:  key,
		Notation: notation.NotationStandard,
	})}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return logSvc.NewWriter(tx).Create(ctx, &l)
	})).To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return logSvc.NewWriter(tx).Delete(ctx, l.Key)
		})).To(Succeed())
	})
	return l.ResourceID()
}

// createGraphArc creates a graph Arc named name whose one node reads key.
func createGraphArc(ctx SpecContext, name string, key channel.Key) arc.Arc {
	GinkgoHelper()
	a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
		Name: name,
		Source: arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
			Nodes: graph.Nodes{{Key: "n1"}},
			Inputs: map[string]msgpack.EncodedJSON{
				"n1": {"type": "on", "channel": key},
			},
		}}},
	}}}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return arcSvc.NewWriter(tx).Create(ctx, &a)
	})).To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return arcSvc.NewWriter(tx).Delete(ctx, a.Base().Key)
		})).To(Succeed())
	})
	return a
}

// renameArc renames a, so that an import of it does not collide with it.
func renameArc(ctx SpecContext, a arc.Arc, name string) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return arcSvc.NewWriter(tx).Apply(
			ctx,
			a.Base().Key,
			arc.NewSetAction(arc.SetPayload{Path: []string{"name"}, Value: name}),
		)
	})).To(Succeed())
}

// memberOfType returns the decoded body of the one file in files of type t.
func memberOfType(files zip.Files, t string) map[string]any {
	GinkgoHelper()
	var found []map[string]any
	for _, b := range files {
		if m := decode(b); m["type"] == t {
			found = append(found, m)
		}
	}
	Expect(found).To(HaveLen(1))
	return found[0]
}

// importedLogChannels returns the channels of the entries of the one log in proj.
func importedLogChannels(ctx SpecContext, proj project.Key) []channel.Key {
	GinkgoHelper()
	id := childOfType(childrenOf(ctx, project.ResourceID(proj)), resource.TypeLog).ID
	var l log.Log
	Expect(logSvc.NewRetrieve().
		Where(log.MatchKeys(MustSucceed(uuid.Parse(id.Key)))).
		Entry(&l).
		Exec(ctx, tx)).To(Succeed())
	keys := make([]channel.Key, len(l.Channels))
	for i, e := range l.Channels {
		keys[i] = e.Channel
	}
	return keys
}

var _ = Describe("Channel links", func() {
	It("Should name each channel by its path and bind it again on import", func(
		ctx SpecContext,
	) {
		folder, name := "links_"+uuid.New().String()[:8], "pt_01"
		key := createFolderChannel(ctx, folder, name)
		src := createProject(ctx, "Links")
		files := exportBundle(ctx, "Links", map[string]resource.ID{
			"pressures.json": createLinkedLog(ctx, src.Key, key),
		})
		Expect(memberOfType(files, "log")["channels"]).To(ConsistOf(
			HaveKeyWithValue("channel", folder+"."+name),
		))
		proj := MustSucceed(importFiles(ctx, files, "Fallback.zip"))
		Expect(importedLogChannels(ctx, proj.Key)).To(Equal([]channel.Key{key}))
	})

	DescribeTable("Should empty the raw key of a channel that the Core never had in "+
		"v0.62, and tell it", func(
		ctx SpecContext,
		files func(name string, key channel.Key) zip.Files,
	) {
		key := createFolderChannel(ctx, "links_"+uuid.New().String()[:8], "pt_03")
		name := uuid.New().String()
		b := MustSucceed(svc.Decode(
			ctx,
			files(name, key),
			name+".zip",
			readAll,
			func(access.Action, resource.ID) bool { return true },
		))
		tx = DeferClose(db.OpenTx())
		proj := MustSucceed(svc.Import(ctx, tx, b))
		Expect(importedLogChannels(ctx, proj.Key)).To(BeEmpty())
		var found []status.Status[any]
		Expect(statusSvc.NewRetrieve[any]().
			Where(status.MatchNames[any](name)).
			Entries(&found).
			Exec(ctx, tx)).To(Succeed())
		Expect(found).To(ConsistOf(SatisfyAll(
			HaveField("Message", "Imported with links by channel key"),
			HaveField("Description", HaveSuffix(
				fmt.Sprintf("\n- `Pressures.json`: key %d", key),
			)),
		)))
	},
		Entry("in a version 1 bundle", func(name string, key channel.Key) zip.Files {
			return zip.Files{
				"manifest.json": bundleManifest(name),
				"Pressures.json": MustSucceed(json.Marshal(map[string]any{
					"version":  5,
					"type":     "log",
					"name":     "Pressures",
					"channels": []any{map[string]any{"channel": key}},
				})),
			}
		}),
		Entry("in a layout file of an old Console", func(
			_ string, key channel.Key,
		) zip.Files {
			return zip.Files{
				"LAYOUT.json": legacyLayoutFile(map[string]map[string]any{
					"k1": {"key": "k1", "type": "log", "name": "Pressures"},
				}),
				"Pressures.json": legacyLogState(
					map[string]any{"channels": []any{key}},
				),
			}
		}),
	)

	It("Should list every missing path and import nothing", func(ctx SpecContext) {
		files := zip.Files{
			"manifest.json": bundleManifest("Missing"),
			"Pressures.json": MustSucceed(json.Marshal(map[string]any{
				"version": 5,
				"type":    "log",
				"name":    "Pressures",
				"channels": []any{
					map[string]any{"channel": "plant.b"},
					map[string]any{"channel": "plant.a"},
				},
			})),
		}
		Expect(importFiles(ctx, files, "Missing.zip")).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`no channel is at "plant.a", "plant.b"`)),
		))
	})

	It("Should refuse the path of a channel that only another project holds", func(
		ctx SpecContext,
	) {
		stand := project.Project{Name: uuid.New().String()}
		folder := uuid.New().String()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := projectSvc.NewWriter(tx).Create(ctx, &stand); err != nil {
				return err
			}
			g := group.Group{
				Name:   folder,
				Scope:  resource.TypeChannel,
				Parent: new(stand.ResourceID()),
			}
			if err := groupSvc.NewWriter(tx).Create(ctx, &g); err != nil {
				return err
			}
			return channelSvc.NewWriter(tx).Create(ctx, &channel.Channel{
				Name:     "pt_01",
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    &g.Key,
			})
		})).To(Succeed())
		name := uuid.New().String()
		files := zip.Files{
			"manifest.json": bundleManifest(name),
			"Pressures.json": MustSucceed(json.Marshal(map[string]any{
				"version":  5,
				"type":     "log",
				"name":     "Pressures",
				"channels": []any{map[string]any{"channel": folder + ".pt_01"}},
			})),
		}
		Expect(importFiles(ctx, files, name+".zip")).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`no channel is at "`+folder+`.pt_01"`)),
		))
	})

	It("Should name a graph Arc's channel inputs by path beside the other files", func(
		ctx SpecContext,
	) {
		folder, name := "links_"+uuid.New().String()[:8], "pt_02"
		key := createFolderChannel(ctx, folder, name)
		src := createProject(ctx, "Mixed")
		a := createGraphArc(ctx, "Graph "+folder, key)
		files := exportBundle(ctx, src.Name, map[string]resource.ID{
			"pressures.json": createLinkedLog(ctx, src.Key, key),
			"graph.json":     a.ResourceID(),
		})
		files["controls.json"] = bundlePanel("graph.json")
		Expect(memberOfType(files, "log")["channels"]).To(ConsistOf(
			HaveKeyWithValue("channel", folder+"."+name),
		))
		node := HaveKeyWithValue("n1", HaveKeyWithValue("channel", folder+"."+name))
		Expect(memberOfType(files, "arc-automation")["source"]).To(
			HaveKeyWithValue("graph", HaveKeyWithValue("inputs", node)),
		)
		renameArc(ctx, a, "Source "+folder)
		proj := MustSucceed(importFiles(ctx, files, "Fallback.zip"))
		Expect(importedLogChannels(ctx, proj.Key)).To(Equal([]channel.Key{key}))
		children := childrenOf(ctx, project.ResourceID(proj.Key))
		panelID := childOfType(children, resource.TypePanel).ID
		arcID := firstTabResource(retrievePanel(ctx, panelID))
		var res arc.Arc
		Expect(arcSvc.NewRetrieve().
			Where(arc.MatchKeys(MustSucceed(uuid.Parse(arcID.Key)))).
			Entry(&res).
			Exec(ctx, tx)).To(Succeed())
		graphSrc, ok := res.Base().Source.Variant.(arc.GraphSource)
		Expect(ok).To(BeTrue())
		Expect(graphSrc.Graph.Inputs["n1"]["channel"]).To(BeNumerically("==", key))
	})

	It("Should list a graph Arc's missing path with the other files' paths", func(
		ctx SpecContext,
	) {
		folder := "links_" + uuid.New().String()[:8]
		path := folder + ".pt_04"
		key := createFolderChannel(ctx, folder, "pt_04")
		src := createProject(ctx, "Missing graph")
		a := createGraphArc(ctx, "Graph "+folder, key)
		files := exportBundle(ctx, src.Name, map[string]resource.ID{
			"pressures.json": createLinkedLog(ctx, src.Key, key),
			"graph.json":     a.ResourceID(),
		})
		files["controls.json"] = bundlePanel("graph.json")
		suffixes := map[any]string{"arc-automation": "_arc", "log": "_log"}
		for name, b := range files {
			if suffix, ok := suffixes[decode(b)["type"]]; ok {
				files[name] = []byte(strings.ReplaceAll(
					string(b),
					strconv.Quote(path),
					strconv.Quote(path+suffix),
				))
			}
		}
		renameArc(ctx, a, "Source "+folder)
		Expect(importFiles(ctx, files, "Missing.zip")).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"no channel is at %q, %q", path+"_arc", path+"_log",
			)),
		))
	})
})

var _ = Describe("Channel links during a concurrent rename", func() {
	var (
		folder, first, second string
		oldFolder             group.Key
		oldFirst, oldSecond   channel.Key
		files                 zip.Files
	)
	// createFolder makes a channel folder named folder that holds the channels first
	// and second, and returns the key of the folder and the keys of the channels.
	createFolder := func(
		ctx SpecContext,
		tx gorp.Tx,
	) (group.Key, []channel.Key, error) {
		g := group.Group{Name: folder, Scope: resource.TypeChannel}
		if err := groupSvc.NewWriter(tx).Create(ctx, &g); err != nil {
			return group.Key{}, nil, err
		}
		chs := []channel.Channel{{Name: first}, {Name: second}}
		for i := range chs {
			chs[i].DataType, chs[i].Virtual, chs[i].Group = telem.Float32T, true, &g.Key
		}
		if err := channelSvc.NewWriter(tx).CreateMany(ctx, &chs); err != nil {
			return group.Key{}, nil, err
		}
		return g.Key, []channel.Key{chs[0].Key(), chs[1].Key()}, nil
	}

	BeforeEach(func(ctx SpecContext) {
		folder = "links_" + uuid.New().String()[:8]
		first, second = folder+"_first", folder+"_second"
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			var (
				keys []channel.Key
				err  error
			)
			if oldFolder, keys, err = createFolder(ctx, tx); err != nil {
				return err
			}
			oldFirst, oldSecond = keys[0], keys[1]
			return nil
		})).To(Succeed())
		files = zip.Files{
			"manifest.json": bundleManifest("Remade"),
			"Pressures.json": MustSucceed(json.Marshal(map[string]any{
				"version": 5,
				"type":    "log",
				"name":    "Pressures",
				"channels": []any{
					map[string]any{"channel": folder + "." + first},
					map[string]any{"channel": folder + "." + second},
				},
			})),
		}
	})

	// remake renames the folder and its channels, then makes a new folder with the old
	// name that holds new channels with the old names, and returns their keys.
	remake := func(ctx SpecContext, tx gorp.Tx) ([]channel.Key, error) {
		if err := groupSvc.NewWriter(tx).
			Rename(ctx, oldFolder, folder+"_old"); err != nil {
			return nil, err
		}
		w := channelSvc.NewWriter(tx)
		if err := w.Rename(ctx, oldFirst, first+"_old", false); err != nil {
			return nil, err
		}
		if err := w.Rename(ctx, oldSecond, second+"_old", false); err != nil {
			return nil, err
		}
		_, keys, err := createFolder(ctx, tx)
		return keys, err
	}

	importDecoded := func(ctx SpecContext, b bundle.Bundle) []channel.Key {
		GinkgoHelper()
		tx = DeferClose(db.OpenTx())
		return importedLogChannels(ctx, MustSucceed(svc.Import(ctx, tx, b)).Key)
	}

	It(
		"Should resolve every path as before a rename that starts during the decode",
		func(ctx SpecContext) {
			renamed := make(chan error, 1)
			var once sync.Once
			readable := func(id resource.ID) bool {
				if id == channel.ResourceID(oldFirst) {
					once.Do(func() {
						go func() {
							defer GinkgoRecover()
							renamed <- db.WithTx(ctx, func(tx gorp.Tx) error {
								_, err := remake(ctx, tx)
								return err
							})
						}()
						// A decode that reads the live database would read the
						// second path after the rename commits.
						select {
						case err := <-renamed:
							renamed <- err
						case <-time.After(100 * time.Millisecond):
						}
					})
				}
				return true
			}
			b := MustSucceed(svc.Decode(ctx, files, "Remade.zip", readable, nil))
			Eventually(renamed).WithTimeout(10 * time.Second).Should(Receive(Succeed()))
			Expect(importDecoded(ctx, b)).To(Equal([]channel.Key{oldFirst, oldSecond}))
		},
		SpecTimeout(30*time.Second),
	)

	It(
		"Should wait for an open rename and resolve every path as after it",
		func(ctx SpecContext) {
			type result struct {
				b   bundle.Bundle
				err error
			}
			writing := DeferClose(db.OpenTx())
			remade := MustSucceed(remake(ctx, writing))
			decoded := make(chan result, 1)
			go func() {
				defer GinkgoRecover()
				b, err := svc.Decode(ctx, files, "Remade.zip", readAll, nil)
				decoded <- result{b, err}
			}()
			Consistently(decoded).WithTimeout(100 * time.Millisecond).
				ShouldNot(Receive())
			Expect(writing.Commit(ctx)).To(Succeed())
			var res result
			Eventually(decoded).WithTimeout(10 * time.Second).Should(Receive(&res))
			Expect(importDecoded(ctx, MustSucceed(res.b, res.err))).To(Equal(remade))
		},
		SpecTimeout(30*time.Second),
	)
})
