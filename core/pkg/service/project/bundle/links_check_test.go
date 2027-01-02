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
	"context"
	"encoding/json/v2"
	"slices"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project/bundle"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// linkCheckType is the type of the files that linkImporter decodes.
const linkCheckType = "link_check"

// linkImporter decodes the channel paths of a file, and runs between before it decodes
// the second file of an import.
type linkImporter struct {
	between func()
	decoded *int
}

func (l linkImporter) Decode(_ context.Context, env imex.Envelope) (imex.Write, error) {
	if *l.decoded++; *l.decoded == 2 {
		l.between()
	}
	if _, err := env.Decode[struct {
		Channels []channel.Key `json:"channels"`
	}](); err != nil {
		return nil, err
	}
	return func(context.Context, gorp.Tx, imex.ImportOptions) (resource.ID, error) {
		return resource.ID{}, nil
	}, nil
}

func (linkImporter) Lift(
	_ context.Context,
	env imex.Envelope,
) (imex.Envelope, error) {
	return env, nil
}

func (linkImporter) Match(map[string]any) bool { return false }

func (linkImporter) RequiresLinks() bool { return false }

func (linkImporter) Format(string) imex.Format { return imex.Format{} }

var _ = Describe("Import link checks", func() {
	uniqueName := channeltestutil.UniqueChannelName
	createFolder := func(ctx SpecContext, name string) group.Key {
		GinkgoHelper()
		g := group.Group{Name: name, Scope: resource.TypeChannel}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g.Key
	}
	setHandle := func(
		ctx context.Context,
		w group.Writer,
		key group.Key,
		handle string,
	) error {
		return w.Apply(ctx, key, group.NewSetAction(group.SetPayload{
			Path: []string{"handle"}, Value: handle,
		}))
	}
	createIn := func(ctx SpecContext, g group.Key) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Handle:   uniqueName(),
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &g,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	linkFile := func(paths ...string) []byte {
		GinkgoHelper()
		return MustSucceed(json.Marshal(map[string]any{
			"version":  1,
			"type":     linkCheckType,
			"name":     "Links",
			"channels": paths,
		}))
	}
	// missing matches the error that lists paths as the only paths that match no
	// channel.
	missing := func(paths ...string) types.GomegaMatcher {
		quoted := slices.Sorted(slices.Values(paths))
		for i, p := range quoted {
			quoted[i] = strconv.Quote(p)
		}
		return SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"no channel is at "+strings.Join(quoted, ", ")+": ",
			)),
		)
	}

	// world is the files of one import and the change that another viewer starts
	// between them. before and after hold the paths that match no channel before and
	// after the change.
	type world struct {
		files         [2][]string
		change        func(ctx SpecContext, tx gorp.Tx) error
		before, after []string
	}

	DescribeTable(
		"Should resolve every path of one import against one state when "+
			"another viewer changes the channel folders during it",
		func(ctx SpecContext, build func(ctx SpecContext) world) {
			w := build(ctx)
			var (
				decoded   int
				changed   = make(chan struct{})
				changeErr error
				result    = make(chan error, 1)
			)
			registry := imex.NewService()
			Expect(registry.RegisterImporter(linkCheckType, linkImporter{
				decoded: &decoded,
				between: func() {
					go func() {
						defer close(changed)
						changeErr = db.WithTx(ctx, func(tx gorp.Tx) error {
							return w.change(ctx, tx)
						})
					}()
					// A decode that holds one state blocks the change until it ends,
					// so a timeout here is not a failure.
					select {
					case <-changed:
					case <-time.After(time.Second):
					}
				},
			})).To(Succeed())
			s := MustSucceed(bundle.NewService(bundle.Config{
				Retention:   retentionSvc,
				Resource:    resourceSvc,
				Project:     projectSvc,
				Group:       groupSvc,
				Panel:       panelSvc,
				ImEx:        registry,
				Channel:     channelSvc,
				Calculation: calculationSvc,
				Arc:         arcSvc,
				Task:        taskSvc,
				Status:      statusSvc,
				DB:          db,
			}))
			files := zip.Files{
				"manifest.json": bundleManifest("Links"),
				"1.json":        linkFile(w.files[0]...),
				"2.json":        linkFile(w.files[1]...),
			}
			go func() {
				_, err := s.Decode(ctx, files, "Links.zip", readAll, nil)
				result <- err
			}()
			var err error
			Eventually(result).WithTimeout(20 * time.Second).Should(Receive(&err))
			Eventually(changed).WithTimeout(20 * time.Second).Should(BeClosed())
			Expect(changeErr).ToNot(HaveOccurred())
			Expect(decoded).To(Equal(2))
			Expect(err).To(SatisfyAny(missing(w.before...), missing(w.after...)))
		},
		Entry("a swap of the handles of two folders", func(ctx SpecContext) world {
			a, b := uniqueName(), uniqueName()
			aKey, bKey := createFolder(ctx, a), createFolder(ctx, b)
			x, y := createIn(ctx, aKey), createIn(ctx, bKey)
			return world{
				files: [2][]string{{a + "." + x.Handle}, {a + "." + y.Handle}},
				change: func(ctx SpecContext, tx gorp.Tx) error {
					w := groupSvc.NewWriter(tx)
					t := uniqueName()
					if err := setHandle(ctx, w, aKey, t); err != nil {
						return err
					}
					return setHandle(ctx, w, bKey, a)
				},
				before: []string{a + "." + y.Handle},
				after:  []string{a + "." + x.Handle},
			}
		}),
		Entry("a move of a channel to another folder", func(ctx SpecContext) world {
			a, b := uniqueName(), uniqueName()
			aKey, bKey := createFolder(ctx, a), createFolder(ctx, b)
			c := createIn(ctx, aKey)
			return world{
				files: [2][]string{{a + "." + c.Handle}, {b + "." + c.Handle}},
				change: func(ctx SpecContext, tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).SetGroup(ctx, &bKey, c.Key())
				},
				before: []string{b + "." + c.Handle},
				after:  []string{a + "." + c.Handle},
			}
		}),
		Entry("a new handle of a folder and a new empty folder of its old handle",
			func(ctx SpecContext) world {
				a, z := uniqueName(), uniqueName()
				aKey := createFolder(ctx, a)
				x, y := createIn(ctx, aKey), createIn(ctx, aKey)
				return world{
					files: [2][]string{
						{a + "." + x.Handle},
						{a + "." + y.Handle, z + "." + y.Handle},
					},
					change: func(ctx SpecContext, tx gorp.Tx) error {
						if err := setHandle(
							ctx,
							groupSvc.NewWriter(tx),
							aKey,
							z,
						); err != nil {
							return err
						}
						g := group.Group{Name: a, Scope: resource.TypeChannel}
						return groupSvc.NewWriter(tx).Create(ctx, &g)
					},
					before: []string{z + "." + y.Handle},
					after:  []string{a + "." + x.Handle, a + "." + y.Handle},
				}
			},
		),
		Entry(
			"a new handle of a folder, a new folder of its old handle, and a move into it",
			func(ctx SpecContext) world {
				a, z := uniqueName(), uniqueName()
				aKey := createFolder(ctx, a)
				x, y := createIn(ctx, aKey), createIn(ctx, aKey)
				return world{
					files: [2][]string{
						{a + "." + x.Handle},
						{a + "." + y.Handle, z + "." + x.Handle},
					},
					change: func(ctx SpecContext, tx gorp.Tx) error {
						if err := setHandle(
							ctx,
							groupSvc.NewWriter(tx),
							aKey,
							z,
						); err != nil {
							return err
						}
						g := group.Group{Name: a, Scope: resource.TypeChannel}
						if err := groupSvc.NewWriter(tx).Create(ctx, &g); err != nil {
							return err
						}
						return channelSvc.NewWriter(tx).SetGroup(ctx, &g.Key, y.Key())
					},
					before: []string{z + "." + x.Handle},
					after:  []string{a + "." + x.Handle},
				}
			},
		),
	)
})
