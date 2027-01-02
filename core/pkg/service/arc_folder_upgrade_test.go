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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	svcarc "github.com/synnaxlabs/synnax/pkg/service/arc"
	arcfolder "github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	folderv0 "github.com/synnaxlabs/synnax/pkg/service/arc/folder/versions/v0"
	arcversions "github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	arcv4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Arc folder upgrade", func() {
	// A v0.62 Core named an Arc folder a directory: in the name of its table, in the
	// field of an Arc that points at it, and in the channels that announce it.
	It("Should keep the folders of a v0.62 store, the Arcs in them, and the keys of "+
		"their channels", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		channels := storeV062(
			ctx,
			n,
			[]string{
				"sy_arc_directory_set",
				"sy_arc_directory_delete",
				"sy_arc_directory_action_set",
			},
			func(cs []channelv1.Channel) {
				for i := range cs {
					cs[i].Internal, cs[i].DataType = true, telem.JSONT
				}
				cs[1].DataType = telem.UUIDT
			},
		)
		root := folderv0.Directory{Key: uuid.New(), Name: "Arcs"}
		lib := folderv0.Directory{Key: uuid.New(), Name: "lib", Parent: &root.Key}
		storeFoldersV062(ctx, n, root, lib)
		markAppliedBefore(
			ctx,
			n.DB,
			"Arc",
			arcversions.NewMigrations(root.Key, nil),
			"v63_arc_compile_keys",
		)
		a := arcv4.Arc{Variant: arcv4.ModuleArc{Base: arcv4.Base{
			Key:       uuid.New(),
			Name:      "tank",
			Directory: &lib.Key,
			Source: arcv4.Source{Variant: arcv4.TextSource{
				Text: text.Text{Doc: text.Create("")},
			}},
		}}}
		Expect(gorp.WrapWriter[arcv4.Key, *arcv4.Arc](n.DB).Set(ctx, &a)).To(Succeed())

		l := MustOpenContext(layer.Open(ctx, n))
		var folders []arcfolder.Folder
		Expect(l.Arc.NewFolderRetrieve().Entries(&folders).Exec(ctx, n.DB)).
			To(Succeed())
		Expect(folders).To(ConsistOf(
			arcfolder.Folder{Key: root.Key, Name: "Arcs"},
			arcfolder.Folder{
				Key: lib.Key, Name: "lib", Handle: "lib", Parent: &root.Key,
			},
		))
		Expect(rowsOf(ctx, n.DB, foldersV062)).To(BeEmpty())
		var upgraded svcarc.Arc
		Expect(l.Arc.NewRetrieve().
			Where(svcarc.MatchFolders(lib.Key)).
			Entry(&upgraded).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(upgraded.Base().Key).To(Equal(a.Base().Key))
		for i, name := range []string{
			arcfolder.SetChannelName,
			arcfolder.DeleteChannelName,
			arcfolder.ActionChannelName,
		} {
			var ch channel.Channel
			Expect(l.Channel.NewRetrieve().
				Where(channel.MatchHandles(name)).
				Entry(&ch).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(ch.Key()).To(Equal(channels[i].Key()))
		}
	})
})
