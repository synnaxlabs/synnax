// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unit_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Modified", func() {
	const unknown = "2175161a62710248f09740f07840553b47c89acf"
	var (
		e      *env
		svc    *unit.Service
		rig    project.Project
		events log.Log
	)
	BeforeEach(func(ctx SpecContext) {
		e = openEnv(ctx)
		svc = e.open()
		rig = project.Project{Name: "Rig"}
		e.write(ctx, func(tx gorp.Tx) error {
			return e.Project.NewWriter(tx).Create(ctx, &rig)
		})
		events = defaults.Fill(log.Log{Name: "Events", Project: &rig.Key})
		e.write(ctx, func(tx gorp.Tx) error {
			return e.Log.NewWriter(tx).Create(ctx, &events)
		})
	})
	modified := func(ctx context.Context, p *project.Key) (differs bool, err error) {
		err = e.db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
			differs, err = svc.Modified(ctx, snap, p)
			return err
		})
		return differs, err
	}
	// exported returns the files that the Core writes for units.
	exported := func(ctx context.Context, units session.Units) files {
		GinkgoHelper()
		out := make(files)
		Expect(e.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
			written, _, err := e.Applier.Export(ctx, snap, units, nil)
			if err != nil {
				return err
			}
			for _, f := range written {
				if out[f.Path], err = f.Content(); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		return out
	}
	ofRig := func() session.Units {
		return session.Units{Projects: []project.Key{rig.Key}}
	}
	// commitUnit makes a commit with on the last one of the project Rig in folder, or
	// of the Global tier when p is nil.
	commitUnit := func(
		ctx context.Context,
		p *project.Key,
		on files,
		folder string,
	) git.Hash {
		GinkgoHelper()
		hash := e.push(ctx, "main", "", on)
		e.apply(ctx, p, hash, folder)
		return hash
	}
	hide := func(ctx context.Context) {
		GinkgoHelper()
		e.write(ctx, func(tx gorp.Tx) error {
			_, err := e.Log.NewWriter(tx).Apply(
				ctx, events.Key, log.NewSetTimestampsHiddenAction(
					log.SetTimestampsHiddenPayload{TimestampsHidden: true},
				),
			)
			return err
		})
	}
	createColor := func(ctx context.Context) {
		GinkgoHelper()
		e.write(ctx, func(tx gorp.Tx) error {
			return e.Color.NewWriter(tx).Create(ctx, &color.Named{Name: "Hot"})
		})
	}

	Describe("A project", func() {
		It("Should be false while the records are the ones of the commit", func(
			ctx SpecContext,
		) {
			e.follow(ctx, "")
			commitUnit(ctx, &rig.Key, exported(ctx, ofRig()), "projects/rig")
			Expect(modified(ctx, &rig.Key)).To(BeFalse())
		})

		It("Should be true after a change", func(ctx SpecContext) {
			e.follow(ctx, "")
			commitUnit(ctx, &rig.Key, exported(ctx, ofRig()), "projects/rig")
			hide(ctx)
			Expect(modified(ctx, &rig.Key)).To(BeTrue())
		})

		It("Should be true for a new record", func(ctx SpecContext) {
			e.follow(ctx, "")
			commitUnit(ctx, &rig.Key, exported(ctx, ofRig()), "projects/rig")
			e.write(ctx, func(tx gorp.Tx) error {
				l := defaults.Fill(log.Log{Name: "Alarms", Project: &rig.Key})
				return e.Log.NewWriter(tx).Create(ctx, &l)
			})
			Expect(modified(ctx, &rig.Key)).To(BeTrue())
		})

		It("Should be true for a deleted record", func(ctx SpecContext) {
			e.follow(ctx, "")
			commitUnit(ctx, &rig.Key, exported(ctx, ofRig()), "projects/rig")
			e.write(ctx, func(tx gorp.Tx) error {
				return e.Log.NewWriter(tx).Delete(ctx, events.Key)
			})
			Expect(modified(ctx, &rig.Key)).To(BeTrue())
		})

		It("Should compare with the last commit, not with the branch", func(
			ctx SpecContext,
		) {
			e.follow(ctx, "")
			before := exported(ctx, ofRig())
			hash := commitUnit(ctx, &rig.Key, before, "projects/rig")
			hide(ctx)
			e.push(ctx, "main", hash, exported(ctx, ofRig()))
			Expect(modified(ctx, &rig.Key)).To(BeTrue())
		})

		It("Should ignore the changes of another project and of the Global tier", func(
			ctx SpecContext,
		) {
			e.follow(ctx, "")
			commitUnit(ctx, &rig.Key, exported(ctx, ofRig()), "projects/rig")
			e.project(ctx)
			createColor(ctx)
			Expect(modified(ctx, &rig.Key)).To(BeFalse())
		})

		It("Should read the folder of the remote and the folder of the unit", func(
			ctx SpecContext,
		) {
			e.follow(ctx, "synnax/config")
			moved := lo.MapKeys(exported(ctx, ofRig()), func(_, p string) string {
				if p == "synnax.json" {
					return "synnax/config/" + p
				}
				return "synnax/config/projects/old_rig/" + p[len("projects/rig/"):]
			})
			commitUnit(ctx, &rig.Key, moved, "projects/old_rig")
			Expect(modified(ctx, &rig.Key)).To(BeFalse())
			hide(ctx)
			Expect(modified(ctx, &rig.Key)).To(BeTrue())
		})
	})

	Describe("The Global tier", func() {
		It("Should compare only the Global records", func(ctx SpecContext) {
			e.follow(ctx, "")
			commitUnit(ctx, nil, exported(ctx, session.Units{}), "")
			hide(ctx)
			Expect(modified(ctx, nil)).To(BeFalse())
			createColor(ctx)
			Expect(modified(ctx, nil)).To(BeTrue())
		})

		It("Should be true when the commit has only projects", func(ctx SpecContext) {
			e.follow(ctx, "")
			createColor(ctx)
			on := exported(ctx, ofRig())
			delete(on, "synnax.json")
			commitUnit(ctx, nil, on, "")
			Expect(modified(ctx, nil)).To(BeTrue())
		})
	})

	It("Should refuse a commit with no file in the folder of the unit", func(
		ctx SpecContext,
	) {
		e.follow(ctx, "synnax")
		commitUnit(ctx, &rig.Key, exported(ctx, ofRig()), "projects/rig")
		Expect(modified(ctx, &rig.Key)).Error().To(MatchError(unit.ErrNoFolder))
	})

	It("Should refuse a commit that the Core does not hold", func(ctx SpecContext) {
		e.follow(ctx, "")
		e.apply(ctx, &rig.Key, unknown, "projects/rig")
		Expect(modified(ctx, &rig.Key)).Error().To(SatisfyAll(
			MatchError(query.ErrNotFound), Not(MatchError(unit.ErrNoFolder)),
		))
	})

	It("Should refuse a unit with no commit", func(ctx SpecContext) {
		e.follow(ctx, "")
		Expect(modified(ctx, &rig.Key)).Error().To(MatchError(query.ErrNotFound))
	})

	It("Should refuse a Core with no remote", func(ctx SpecContext) {
		e.write(ctx, func(tx gorp.Tx) error {
			return e.Commit.NewWriter(tx).Set(ctx, &commit.Commit{Hash: unknown})
		})
		Expect(modified(ctx, nil)).Error().To(MatchError(query.ErrNotFound))
	})
})
