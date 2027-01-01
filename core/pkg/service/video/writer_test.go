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
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/video"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// createVideo stores a video view in the suite project.
func createVideo(ctx context.Context, v video.Video) video.Video {
	GinkgoHelper()
	v.Project = &proj.Key
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).Create(ctx, &v)
	})).To(Succeed())
	return v
}

func retrieveVideo(ctx context.Context, key video.Key) video.Video {
	GinkgoHelper()
	var v video.Video
	Expect(svc.NewRetrieve().Where(video.MatchKeys(key)).Entry(&v).Exec(ctx, db)).
		To(Succeed())
	return v
}

func setName(name string) video.Action {
	return video.NewSetAction(video.SetPayload{Path: []string{"name"}, Value: name})
}

var _ = Describe("Writer", func() {
	Describe("Create", func() {
		It("Should store the video view under a new key", func(ctx SpecContext) {
			v := createVideo(ctx, video.Video{Name: "Test Stand", Channel: &ch})
			Expect(v.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieveVideo(ctx, v.Key)).To(Equal(v))
		})

		It("Should store a video view that shows no channel", func(ctx SpecContext) {
			v := createVideo(ctx, video.Video{Name: "Empty"})
			Expect(retrieveVideo(ctx, v.Key).Channel).To(BeNil())
		})

		It("Should create a global video view", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			v := video.Video{Name: "Global"}
			Expect(svc.NewWriter(tx).Create(ctx, &v)).To(Succeed())
			var res video.Video
			Expect(svc.NewRetrieve().
				Where(video.MatchKeys(v.Key)).
				Entry(&res).
				Exec(ctx, tx)).To(Succeed())
			Expect(res.Project).To(BeNil())
		})

		DescribeTable("Should refuse an invalid video view",
			func(ctx SpecContext, change func(*video.Video), message string) {
				tx := DeferClose(db.OpenTx())
				v := video.Video{Name: "Invalid", Project: &proj.Key}
				change(&v)
				Expect(svc.NewWriter(tx).Create(ctx, &v)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("no name", func(v *video.Video) { v.Name = "" }, "name: required"),
			Entry("a project that does not exist", func(v *video.Video) {
				v.Project = new(uuid.New())
			}, "does not exist"),
		)

		It("Should refuse a video view whose key exists", func(ctx SpecContext) {
			stored := createVideo(ctx, video.Video{Name: "Stored"})
			tx := DeferClose(db.OpenTx())
			Expect(svc.NewWriter(tx).Create(ctx, &video.Video{
				Key: stored.Key, Name: "Overwritten", Project: &proj.Key,
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("video %s already exists", stored.Key)),
			))
			Expect(retrieveVideo(ctx, stored.Key)).To(Equal(stored))
		})

		It("Should broadcast the create after the commit", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			rec := &Recorder[video.Key, video.Action]{}
			DeferCleanup(svc.Actions().OnChange(rec.Record))
			v := video.Video{Name: "Broadcast", Project: &proj.Key}
			Expect(svc.NewWriter(tx).WithDispatchKey("dk-1").Create(ctx, &v)).
				To(Succeed())
			Expect(rec.Snapshot()).To(BeEmpty())
			Expect(tx.Commit(ctx)).To(Succeed())
			Expect(rec.Snapshot()).To(HaveExactElements(SatisfyAll(
				HaveField("Key", v.Key),
				HaveField("DispatchKey", "dk-1"),
				HaveField("Actions", []video.Action{
					video.NewCreateAction(video.CreatePayload{Video: v}),
				}),
			)))
		})
	})

	Describe("CreateMany", func() {
		It("Should create each video view", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			vs := []video.Video{
				{Name: "First", Project: &proj.Key},
				{Name: "Second", Project: &proj.Key},
			}
			Expect(svc.NewWriter(tx).CreateMany(ctx, &vs)).To(Succeed())
			var res []video.Video
			Expect(svc.NewRetrieve().
				Where(video.MatchKeys(vs[0].Key, vs[1].Key)).
				Entries(&res).
				Exec(ctx, tx)).To(Succeed())
			Expect(res).To(ConsistOf(vs[0], vs[1]))
		})
	})

	Describe("Delete", func() {
		It("Should delete each video view with a key", func(ctx SpecContext) {
			a := createVideo(ctx, video.Video{Name: "A"})
			b := createVideo(ctx, video.Video{Name: "B"})
			kept := createVideo(ctx, video.Video{Name: "Kept"})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, a.Key, b.Key)
			})).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(video.MatchKeys(a.Key, b.Key)).
				Entries(&[]video.Video{}).
				Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			Expect(retrieveVideo(ctx, kept.Key)).To(Equal(kept))
		})
	})

	Describe("Apply", func() {
		var v video.Video
		BeforeEach(func(ctx SpecContext) {
			v = createVideo(ctx, video.Video{Name: "Before"})
		})

		It("Should set and remove the channel", func(ctx SpecContext) {
			Expect(dispatch(ctx, v.Key, "", []video.Action{
				video.NewSetAction(video.SetPayload{
					Path: []string{"channel"}, Value: ch,
				}),
			})).To(Succeed())
			Expect(retrieveVideo(ctx, v.Key).Channel).To(HaveValue(Equal(ch)))
			Expect(dispatch(ctx, v.Key, "", []video.Action{
				video.NewRemoveAction(video.RemovePayload{Key: "channel"}),
			})).To(Succeed())
			Expect(retrieveVideo(ctx, v.Key).Channel).To(BeNil())
		})

		It("Should broadcast the actions with their dispatch key", func(
			ctx SpecContext,
		) {
			rec := &Recorder[video.Key, video.Action]{}
			DeferCleanup(svc.Actions().OnChange(rec.Record))
			acts := []video.Action{setName("After")}
			Expect(dispatch(ctx, v.Key, "dk-2", acts)).To(Succeed())
			Expect(retrieveVideo(ctx, v.Key).Name).To(Equal("After"))
			Expect(rec.Snapshot()).To(HaveExactElements(SatisfyAll(
				HaveField("Key", v.Key),
				HaveField("DispatchKey", "dk-2"),
				HaveField("Actions", acts),
			), SatisfyAll(
				HaveField("DispatchKey", ""),
				HaveField("Actions", []video.Action{video.NewSetAction(
					video.SetPayload{Path: []string{"handle"}, Value: "after"},
				)}),
			)))
		})

		DescribeTable("Should refuse the whole batch and broadcast nothing",
			func(ctx SpecContext, invalid video.Action, message string) {
				rec := &Recorder[video.Key, video.Action]{}
				DeferCleanup(svc.Actions().OnChange(rec.Record))
				Expect(dispatch(ctx, v.Key, "", []video.Action{
					setName("After"), invalid,
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
				Expect(retrieveVideo(ctx, v.Key)).To(Equal(v))
				Expect(rec.Snapshot()).To(BeEmpty())
			},
			Entry("for an empty name", setName(""), "name: required"),
			Entry("for a set of the key", video.NewSetAction(video.SetPayload{
				Path: []string{"key"}, Value: uuid.New(),
			}), "key"),
			Entry("for a channel the Core never issued",
				video.NewSetAction(video.SetPayload{
					Path: []string{"channel"}, Value: 404,
				}), "channel 404 was never issued"),
			Entry("for an insert", video.NewInsertAction(video.InsertPayload{
				Path: []string{"name"}, Value: "A",
			}), "name"),
			Entry("for a move", video.NewMoveAction(video.MovePayload{
				Path: []string{"name"}, Key: "A",
			}), "name"),
			Entry("for a create", video.NewCreateAction(video.CreatePayload{
				Video: video.Video{Name: "Overwritten"},
			}), "only the Core dispatches a video view create"),
		)

		It("Should return not found for a key that names no video view", func(
			ctx SpecContext,
		) {
			Expect(dispatch(ctx, uuid.New(), "", []video.Action{setName("After")})).
				To(MatchError(query.ErrNotFound))
		})
	})
})

var _ = Describe("Retrieve", func() {
	It("Should retrieve the video views of a project", func(ctx SpecContext) {
		v := createVideo(ctx, video.Video{Name: "In project"})
		var res []video.Video
		Expect(svc.NewRetrieve().
			Where(video.MatchProjects(proj.Key)).
			Entries(&res).
			Exec(ctx, db)).To(Succeed())
		Expect(res).To(ContainElement(v))
	})
})
