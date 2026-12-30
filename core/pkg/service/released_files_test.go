// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"encoding/json/v2"
	"fmt"
	"path/filepath"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	texttestutil "github.com/synnaxlabs/synnax/pkg/service/text/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	// releasedKey is the key of the channel that every file in
	// testdata/released/v0.62.0 links.
	releasedKey channel.Key = 1048583
	// lastSchematicKey is the highest channel key that the schematic files of
	// schematic/testdata/released/v0.62.0 link.
	lastSchematicKey channel.Key = 1048589
)

// released returns the path of the file name in testdata/released/v0.62.0.
func released(name string) string {
	return filepath.Join("testdata", "released", "v0.62.0", name)
}

var _ = Describe("Files of core/v0.62.0", func() {
	var (
		node testutil.Node
		l    *service.Layer
		db   *gorp.DB
		proj project.Project
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		db = node.DB
		l = MustOpenContext(svclayer.Open(ctx, node))
		proj = project.Project{Name: "Fridge"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
	})

	// issue stores a channel for each key of the host up to last, as a v0.62 Core gave
	// them, and returns the name of each one.
	issue := func(ctx SpecContext, last channel.Key) map[channel.Key]string {
		GinkgoHelper()
		names := make(map[channel.Key]string)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := gorp.WrapWriter[channel.Key, *channel.Channel](tx)
			first := distchannel.NewKey(last.Lease(), 1)
			for key := first; key <= last; key++ {
				ch := channel.Channel{
					RawKey:   key,
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}
				if err := w.Set(ctx, &ch); err != nil {
					return err
				}
				names[key] = ch.Name
			}
			return nil
		})).To(Succeed())
		// The open of a store that holds the channels counts their keys as issued.
		Expect(node.Channel.Reserve(ctx, channel.Keys{last})).To(Succeed())
		return names
	}

	// importFile imports the file at path as the import route does, into proj when
	// parented is true.
	importFile := func(ctx SpecContext, path string, parented bool) resource.ID {
		GinkgoHelper()
		name := filepath.Base(path)
		opts := imex.ImportOptions{Filename: name, Retrievable: readAll}
		if parented {
			opts.Parent = project.ResourceID(proj.Key)
		}
		var id resource.ID
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			imp := session.NewImport(ctx, l.ImEx, l.Channel, tx, uuid.Nil(), readAll)
			write, err := imp.Decode(LoadEnvelope(path), name)
			if err != nil {
				return err
			}
			if err := imp.Err(); err != nil {
				return err
			}
			id, err = write(ctx, tx, opts)
			return err
		})).To(Succeed())
		return id
	}

	// importReleased imports the file name of testdata/released/v0.62.0 and returns the
	// key of the record that it creates.
	importReleased := func(ctx SpecContext, name string, parented bool) uuid.UUID {
		GinkgoHelper()
		return MustSucceed(uuid.Parse(importFile(ctx, released(name), parented).Key))
	}

	// exportFile exports the record id as the export route does.
	exportFile := func(ctx SpecContext, id resource.ID) string {
		GinkgoHelper()
		exp := session.NewExport(ctx, l.ImEx, l.Channel, db, readAll)
		return string(MustSucceed(json.Marshal(MustSucceed(exp.Export(id)))))
	}

	retrieveLog := func(ctx SpecContext, key uuid.UUID) log.Log {
		GinkgoHelper()
		var lg log.Log
		Expect(l.Log.NewRetrieve().
			Where(log.MatchKeys(key)).
			Entry(&lg).
			Exec(ctx, db)).To(Succeed())
		return lg
	}

	logChannels := func(ctx SpecContext, key uuid.UUID) []channel.Key {
		GinkgoHelper()
		lg := retrieveLog(ctx, key)
		keys := make([]channel.Key, len(lg.Channels))
		for i, e := range lg.Channels {
			keys[i] = e.Channel
		}
		return keys
	}

	retrievePlot := func(ctx SpecContext, key uuid.UUID) lineplot.LinePlot {
		GinkgoHelper()
		var lp lineplot.LinePlot
		Expect(l.LinePlot.NewRetrieve().
			Where(lineplot.MatchKeys(key)).
			Entry(&lp).
			Exec(ctx, db)).To(Succeed())
		return lp
	}

	plotChannels := func(ctx SpecContext, key uuid.UUID) []channel.Key {
		GinkgoHelper()
		return retrievePlot(ctx, key).Channels.Y1
	}

	cellChannel := func(ctx SpecContext, key uuid.UUID) channel.Key {
		GinkgoHelper()
		var tbl table.Table
		Expect(l.Table.NewRetrieve().
			Where(table.MatchKeys(key)).
			Entry(&tbl).
			Exec(ctx, db)).To(Succeed())
		cell, ok := tbl.Rows[0].Cells[0].Config.Variant.(table.ReadoutCellConfig)
		Expect(ok).To(BeTrue())
		return cell.Channel
	}

	arcInput := func(ctx SpecContext, key uuid.UUID) any {
		GinkgoHelper()
		var a arc.Arc
		Expect(l.Arc.NewRetrieve().
			Where(arc.MatchKeys(key)).
			Entry(&a).
			Exec(ctx, db)).To(Succeed())
		src, ok := a.Base().Source.Variant.(arc.GraphSource)
		Expect(ok).To(BeTrue())
		return src.Graph.Inputs["on_pt"]["channel"]
	}

	It("Should keep the text of a line plot as v0.62 drew it", func(ctx SpecContext) {
		lp := retrievePlot(ctx, importReleased(ctx, "line_plot.json", true))
		small := texttestutil.Fixed(12, 400)
		Expect(lp.Title.TextStyle).To(Equal(texttestutil.Fixed(16, 500)))
		Expect(lp.Axes.X1.LabelStyle).To(Equal(small))
		Expect(lp.Axes.X2.LabelStyle).To(Equal(small))
		Expect(lp.Axes.Y1.LabelStyle).To(Equal(small))
		Expect(lp.Axes.Y2.LabelStyle).To(Equal(small))
		Expect(lp.Axes.Y3.LabelStyle).To(Equal(small))
		Expect(lp.Axes.Y4.LabelStyle).To(Equal(small))
	})

	It("Should keep the text of a log as v0.62 drew it", func(ctx SpecContext) {
		lg := retrieveLog(ctx, importReleased(ctx, "log.json", true))
		Expect(lg.TextStyle).To(Equal(texttestutil.Fixed(13, 400)))
	})

	Describe("On a Core that issued the keys of the files", func() {
		var names map[channel.Key]string
		BeforeEach(func(ctx SpecContext) { names = issue(ctx, lastSchematicKey) })

		It("Should bind the channel of a log", func(ctx SpecContext) {
			Expect(logChannels(ctx, importReleased(ctx, "log.json", true))).
				To(Equal([]channel.Key{releasedKey}))
		})

		It("Should bind the channel of a line plot", func(ctx SpecContext) {
			Expect(plotChannels(ctx, importReleased(ctx, "line_plot.json", true))).
				To(Equal([]channel.Key{releasedKey}))
		})

		It("Should bind the channel of a table cell", func(ctx SpecContext) {
			Expect(cellChannel(ctx, importReleased(ctx, "table.json", true))).
				To(Equal(releasedKey))
		})

		It("Should bind the channel input of a graph Arc", func(ctx SpecContext) {
			Expect(arcInput(ctx, importReleased(ctx, "arc_graph.json", false))).
				To(BeNumerically("==", releasedKey))
		})

		It("Should import a symbol", func(ctx SpecContext) {
			importReleased(ctx, "symbol.json", false)
		})

		It("Should bind the channels of a schematic", func(ctx SpecContext) {
			id := importFile(ctx, filepath.Join(
				"schematic", "testdata", "released", "v0.62.0", "valve_panel_b.json",
			), true)
			Expect(exportFile(ctx, id)).To(SatisfyAll(
				ContainSubstring(fmt.Sprintf(`"command_channel":%q`, names[1048588])),
				ContainSubstring(fmt.Sprintf(`"state_channel":%q`, names[1048587])),
				ContainSubstring(fmt.Sprintf(`"channel":%q`, names[1048589])),
			))
		})

		It("Should bind the channels of a project bundle", func(ctx SpecContext) {
			b := MustSucceed(l.Bundle.Decode(
				ctx, LoadBundle(released("project")), "Stand.zip", readAll, nil,
			))
			tx := DeferClose(db.OpenTx())
			imported := MustSucceed(l.Bundle.Import(ctx, tx, b))
			Expect(tx.Commit(ctx)).To(Succeed())
			Expect(imported.Name).To(Equal("Stand"))
			var lgs []log.Log
			Expect(l.Log.NewRetrieve().Entries(&lgs).Exec(ctx, db)).To(Succeed())
			Expect(lgs).To(HaveLen(1))
			Expect(lgs[0].Channels).To(HaveLen(1))
			Expect(lgs[0].Channels[0].Channel).To(Equal(releasedKey))
		})
	})

	Describe("On a Core that never issued the key of the file", func() {
		It("Should drop the channel entry of a log", func(ctx SpecContext) {
			Expect(logChannels(ctx, importReleased(ctx, "log.json", true))).
				To(BeEmpty())
		})

		// The only node of the graph has no edges, so the text leaves it out.
		It("Should write a graph Arc as text with no channel", func(ctx SpecContext) {
			key := importReleased(ctx, "arc_graph.json", false)
			Expect(sourceOf(ctx, node, key)).To(BeEmpty())
		})
	})
})
