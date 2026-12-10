// Copyright 2026 Synnax Labs, Inc.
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
	"strconv"
	"strings"
	"sync"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/project/bundle"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/defaults"
	xjson "github.com/synnaxlabs/x/encoding/json"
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

// createLinkedLog creates a log in proj with one entry per key.
func createLinkedLog(ctx SpecContext, proj project.Key, keys ...channel.Key) {
	GinkgoHelper()
	l := defaults.Fill(log.Log{Project: &proj, Name: "Pressures"})
	for _, k := range keys {
		l.Channels = append(l.Channels, defaults.Fill(log.ChannelEntry{
			Channel:  k,
			Notation: notation.NotationStandard,
		}))
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return logSvc.NewWriter(tx).Create(ctx, &l)
	})).To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return logSvc.NewWriter(tx).Delete(ctx, l.Key)
		})).To(Succeed())
	})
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
		createLinkedLog(ctx, src.Key, key)
		files, _ := MustSucceed2(svc.Export(ctx, db, src.Key, xjson.Codec, readAll))
		Expect(memberOfType(files, "log")["channels"]).To(ConsistOf(
			HaveKeyWithValue("channel", folder+"."+name),
		))
		proj := MustSucceed(importFiles(ctx, files, "Fallback.zip"))
		Expect(importedLogChannels(ctx, proj.Key)).To(Equal([]channel.Key{key}))
	})

	It("Should keep the raw key of a channel that the exporter cannot retrieve", func(
		ctx SpecContext,
	) {
		key := createFolderChannel(ctx, "links_"+uuid.New().String()[:8], "pt_03")
		src := createProject(ctx, "Hidden links")
		createLinkedLog(ctx, src.Key, key)
		refused := channel.ResourceID(key)
		readable := func(id resource.ID) bool { return id != refused }
		files, _ := MustSucceed2(svc.Export(ctx, db, src.Key, xjson.Codec, readable))
		Expect(memberOfType(files, "log")["channels"]).To(ConsistOf(
			HaveKeyWithValue("channel", BeNumerically("==", key)),
		))
	})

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

	It("Should name a graph Arc's channel inputs by path beside the other files", func(
		ctx SpecContext,
	) {
		folder, name := "links_"+uuid.New().String()[:8], "pt_02"
		key := createFolderChannel(ctx, folder, name)
		src := createProject(ctx, "Mixed")
		createLinkedLog(ctx, src.Key, key)
		a := createGraphArc(ctx, "Graph "+folder, key)
		createPanel(ctx, "Controls", src.Key, leaf(resourceTab(a.ResourceID())))
		files, _ := MustSucceed2(svc.Export(ctx, db, src.Key, xjson.Codec, readAll))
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
		createLinkedLog(ctx, src.Key, key)
		a := createGraphArc(ctx, "Graph "+folder, key)
		createPanel(ctx, "Controls", src.Key, leaf(resourceTab(a.ResourceID())))
		files, _ := MustSucceed2(svc.Export(ctx, db, src.Key, xjson.Codec, readAll))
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
		oldFirst, oldSecond   channel.Key
		files                 zip.Files
	)
	BeforeEach(func(ctx SpecContext) {
		folder = "links_" + uuid.New().String()[:8]
		first, second = folder+"_first", folder+"_second"
		oldFirst = createFolderChannel(ctx, folder, first)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			var ch channel.Channel
			if err := channelSvc.NewRetrieve().
				Where(channel.MatchKeys(oldFirst)).
				Entry(&ch).
				Exec(ctx, tx); err != nil {
				return err
			}
			moved := channel.Channel{
				Name:     second,
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    ch.Group,
			}
			if err := channelSvc.NewWriter(tx).Create(ctx, &moved); err != nil {
				return err
			}
			oldSecond = moved.Key()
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
		var old channel.Channel
		if err := channelSvc.NewRetrieve().
			Where(channel.MatchKeys(oldFirst)).
			Entry(&old).
			Exec(ctx, tx); err != nil {
			return nil, err
		}
		if err := groupSvc.NewWriter(tx).
			Rename(ctx, *old.Group, folder+"_old"); err != nil {
			return nil, err
		}
		if err := channelSvc.NewWriter(tx).RenameMany(
			ctx,
			[]channel.Key{oldFirst, oldSecond},
			[]string{first + "_old", second + "_old"},
			false,
		); err != nil {
			return nil, err
		}
		g := group.Group{Name: folder, Scope: resource.TypeChannel}
		if err := groupSvc.NewWriter(tx).Create(ctx, &g); err != nil {
			return nil, err
		}
		chs := []channel.Channel{{Name: first}, {Name: second}}
		for i := range chs {
			chs[i].DataType, chs[i].Virtual, chs[i].Group = telem.Float32T, true, &g.Key
		}
		if err := channelSvc.NewWriter(tx).CreateMany(ctx, &chs); err != nil {
			return nil, err
		}
		return []channel.Key{chs[0].Key(), chs[1].Key()}, nil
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
			b := MustSucceed(svc.Decode(ctx, files, "Remade.zip", readable))
			Eventually(renamed).WithTimeout(10 * time.Second).Should(Receive(Succeed()))
			Expect(importDecoded(ctx, b)).To(Equal([]channel.Key{oldFirst, oldSecond}))
		},
		SpecTimeout(30*time.Second),
	)

	It(
		"Should resolve every path as after a rename that the decode starts during",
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
				b, err := svc.Decode(ctx, files, "Remade.zip", readAll)
				decoded <- result{b, err}
			}()
			Consistently(decoded).WithTimeout(100 * time.Millisecond).
				ShouldNot(Receive())
			Expect(writing.Commit(ctx)).To(Succeed())
			var res result
			Eventually(decoded).WithTimeout(10 * time.Second).Should(Receive(&res))
			Expect(res.err).ToNot(HaveOccurred())
			Expect(importDecoded(ctx, res.b)).To(Equal(remade))
		},
		SpecTimeout(30*time.Second),
	)
})
