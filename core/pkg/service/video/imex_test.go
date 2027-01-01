// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package video_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/video"
	"github.com/synnaxlabs/synnax/pkg/service/video/versions"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Channel reference", func() {
	It("Should keep a deleted channel, and send no change", func(ctx SpecContext) {
		gone := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 1))[0]
		v := createVideo(ctx, video.Video{Name: "Weak", Channel: &gone})
		rec := &Recorder[video.Key, video.Action]{}
		DeferCleanup(svc.Actions().OnChange(rec.Record))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Delete(ctx, gone, false)
		})).To(Succeed())
		Expect(retrieveVideo(ctx, v.Key)).To(Equal(v))
		Expect(rec.Snapshot()).To(BeEmpty())
		Expect(dispatch(ctx, v.Key, "", []video.Action{setName("After")})).
			To(Succeed())
		Expect(retrieveVideo(ctx, v.Key).Channel).To(HaveValue(Equal(gone)))
	})

	It("Should refuse a channel the Core never issued", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		Expect(svc.NewWriter(tx).Create(ctx, &video.Video{
			Name: "Missing", Project: &proj.Key, Channel: new(channel.Key(404)),
		})).To(MatchError(ContainSubstring("channel 404 was never issued")))
	})
})

var _ = Describe("Range reference", func() {
	createRange := func(ctx SpecContext, key ranger.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rangerSvc.NewWriter(tx).Create(ctx, &ranger.Range{
				Key:       key,
				Name:      "Hot fire",
				TimeRange: telem.NewRangeSeconds(10, 20),
			})
		})).To(Succeed())
	}

	It("Should keep a deleted range, and find it again once it is restored", func(
		ctx SpecContext,
	) {
		key := uuid.New()
		createRange(ctx, key)
		v := createVideo(ctx, video.Video{Name: "Weak", Range: &key})
		rec := &Recorder[video.Key, video.Action]{}
		DeferCleanup(svc.Actions().OnChange(rec.Record))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rangerSvc.NewWriter(tx).Delete(ctx, key)
		})).To(Succeed())
		Expect(retrieveVideo(ctx, v.Key)).To(Equal(v))
		Expect(rec.Snapshot()).To(BeEmpty())
		createRange(ctx, key)
		var held []video.Video
		Expect(svc.NewRetrieve().
			Where(video.MatchRanges(key)).
			Entries(&held).
			Exec(ctx, db)).To(Succeed())
		Expect(held).To(Equal([]video.Video{v}))
	})

	It("Should refuse the zero range", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		Expect(svc.NewWriter(tx).Create(ctx, &video.Video{
			Name: "Zero", Project: &proj.Key, Range: new(uuid.Nil()),
		})).To(MatchError(ContainSubstring("was never issued")))
	})
})

var _ = Describe("ImEx", func() {
	importVideo := func(ctx SpecContext, env imex.Envelope) (resource.ID, error) {
		var id resource.ID
		err := db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			id, err = imexSvc.Import(ctx, tx, env,
				imex.ImportOptions{
					Parent:        proj.ResourceID(),
					RenameIfTaken: true,
				})
			return err
		})
		return id, err
	}
	envelope := func(raw string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal([]byte(raw), &env)).To(Succeed())
		return env
	}

	It("Should import an exported video view under a new key", func(ctx SpecContext) {
		v := createVideo(ctx, video.Video{
			Name: "Exported", Channel: &ch, Range: new(uuid.New()),
		})
		env := MustSucceed(imexSvc.Export(ctx, db, v.ResourceID()))
		Expect(env.Version).To(Equal(versions.Latest))
		Expect(env.Type).To(Equal("video"))
		Expect(env.Name).To(Equal("Exported"))
		id := MustSucceed(importVideo(ctx, WireRoundTrip(env)))
		Expect(id.Type).To(Equal(resource.TypeVideo))
		Expect(id.Key).ToNot(Equal(v.Key.String()))
		// A range is not in a file, so the copy opens at live video.
		v.Key, v.Range = MustSucceed(uuid.Parse(id.Key)), nil
		v.Name, v.Handle = "Exported (1)", "exported_2"
		Expect(retrieveVideo(ctx, v.Key)).To(Equal(v))
	})

	It("Should leave the range out of an export", func(ctx SpecContext) {
		v := createVideo(ctx, video.Video{Name: "Reviewed", Range: new(uuid.New())})
		env := WireRoundTrip(MustSucceed(imexSvc.Export(ctx, db, v.ResourceID())))
		Expect(MustSucceed(env.Decode[map[string]any]())).ToNot(HaveKey("range"))
	})

	DescribeTable(
		"Should import a video view with no channel",
		func(ctx SpecContext, channel string) {
			id := MustSucceed(importVideo(ctx, envelope(
				`{"version": 0, "type": "video", "name": "Other Core"`+channel+`}`,
			)))
			res := retrieveVideo(ctx, MustSucceed(uuid.Parse(id.Key)))
			Expect(res.Name).To(Equal("Other Core"))
			Expect(res.Channel).To(BeNil())
		},
		Entry("for a channel that the Core never issued", `, "channel": 404`),
		Entry(
			"for the 0 that an export writes for a deleted channel",
			`, "channel": 0`,
		),
		Entry("for a file with no channel", ""),
	)

	It("Should keep a range that this Core does not hold", func(ctx SpecContext) {
		key := uuid.New()
		id := MustSucceed(importVideo(ctx, envelope(
			`{"version": 0, "type": "video", "name": "Other Core", "range": "`+
				key.String()+`"}`,
		)))
		res := retrieveVideo(ctx, MustSucceed(uuid.Parse(id.Key)))
		Expect(res.Range).To(HaveValue(Equal(key)))
	})

	It("Should reject a file of no tree with no project", func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := imexSvc.Import(ctx, tx, envelope(
				`{"version": 0, "type": "video", "name": "Loose"}`,
			), imex.ImportOptions{})
			return err
		})).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("parent: must be a project")),
		))
	})

	It("Should refuse an unknown version", func(ctx SpecContext) {
		Expect(importVideo(ctx, envelope(
			`{"version": 99, "type": "video", "name": "Future"}`,
		))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("version")),
		))
	})

	It("Should replace the video view that the options name", func(ctx SpecContext) {
		v := createVideo(ctx, video.Video{Name: "Before", Channel: &ch})
		id := v.ResourceID()
		tx := DeferClose(db.OpenTx())
		Expect(imexSvc.Import(
			ctx,
			tx,
			envelope(`{"version": 0, "type": "video", "name": "After"}`),
			imex.ImportOptions{Parent: proj.ResourceID(), Record: &id},
		)).To(Equal(id))
		var res video.Video
		Expect(svc.NewRetrieve().Where(video.MatchKeys(v.Key)).Entry(&res).
			Exec(ctx, tx)).To(Succeed())
		// A file holds no handle, so the view keeps the one it has.
		Expect(res).To(Equal(video.Video{
			Key: v.Key, Handle: v.Handle, Name: "After", Project: &proj.Key,
		}))
	})

	It("Should return not found for a video view to replace that does not exist", func(
		ctx SpecContext,
	) {
		tx := DeferClose(db.OpenTx())
		Expect(imexSvc.Import(
			ctx,
			tx,
			envelope(`{"version": 0, "type": "video", "name": "After"}`),
			imex.ImportOptions{
				Parent: proj.ResourceID(),
				Record: new(video.ResourceID(uuid.New())),
			},
		)).Error().To(MatchError(query.ErrNotFound))
	})

	It("Should report the form of the files that an export writes", func() {
		Expect(svc.Format("video")).To(Equal(imex.Format{
			Type:       resource.TypeVideo,
			Version:    versions.Latest,
			Definition: "video.Video",
			Links:      versions.Links,
		}))
	})

	It("Should claim no body without a type", func() {
		Expect(svc.Match(map[string]any{"channel": 1})).To(BeFalse())
	})

	It("Should return not found for the export of a missing video view", func(
		ctx SpecContext,
	) {
		Expect(imexSvc.Export(ctx, db, video.ResourceID(uuid.New()))).Error().
			To(MatchError(query.ErrNotFound))
	})
})
