// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime_test

import (
	"context"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	framertestutil "github.com/synnaxlabs/synnax/pkg/service/framer/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/retention/runtime"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

const day = 24 * telem.Hour

// fixture holds the services that retention rules read, on one Core in memory whose
// clock the spec sets.
type fixture struct {
	node     testutil.Node
	services framertestutil.Services
	projects *project.Service
	clock    *timetestutil.Clock
	// now is the time of the clock when the fixture opens, at the start of a day.
	now telem.TimeStamp
	// needs is what cfg.Needs returns.
	needs []runtime.Need
	// diskFull is what cfg.DiskFull returns.
	diskFull bool
	// broken is the channel that storage fails to read, or zero for none. It has an
	// effect once the framer resolves channels with the fixture.
	broken channel.Key
	cfg    runtime.ServiceConfig
}

// Resolve implements channel.Resolver as the channel service does, but fails for
// broken.
func (f *fixture) Resolve(
	ctx context.Context, keys distchannel.Keys,
) (map[channel.Key]distchannel.Channel, error) {
	if f.broken != 0 && slices.Contains(keys, f.broken) {
		return nil, errors.New("disk fault")
	}
	var channels []channel.Channel
	if err := f.services.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&channels).
		Exec(ctx, f.cfg.DB); err != nil {
		return nil, err
	}
	return lo.SliceToMap(
		channels, func(ch channel.Channel) (channel.Key, distchannel.Channel) {
			return ch.Key(), ch.Distribution()
		},
	), nil
}

func openFixture(ctx context.Context) *fixture {
	GinkgoHelper()
	var (
		node  = testutil.NewNode(ctx)
		start = time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC)
		f     = &fixture{
			node:     node,
			services: framertestutil.OpenServices(ctx, node),
			clock:    timetestutil.NewClock(start),
			now:      telem.NewTimeStamp(start),
		}
	)
	f.projects = MustOpen(
		project.OpenService(ctx, project.ServiceConfig{DB: node.DB}),
	)
	f.cfg = runtime.ServiceConfig{
		DB:       node.DB,
		Channel:  f.services.Channel,
		Status:   f.services.Status,
		Clock:    f.clock,
		Needs:    func(context.Context) ([]runtime.Need, error) { return f.needs, nil },
		DiskFull: func() bool { return f.diskFull },
		Retention: MustOpen(retention.OpenService(
			ctx, retention.ServiceConfig{DB: node.DB, Clock: f.clock},
		)),
		Ranger: MustOpen(ranger.OpenService(
			ctx, ranger.ServiceConfig{DB: node.DB, Group: f.services.Group},
		)),
		Framer: MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
			DB:           node.DB,
			Framer:       node.Framer,
			Channel:      f.services.Channel,
			Calculation:  f.services.Calculation,
			ChannelGraph: f.services.ChannelGraph,
		})),
	}
	return f
}

func (f *fixture) write(ctx context.Context, fn func(tx gorp.Tx) error) {
	GinkgoHelper()
	Expect(f.cfg.DB.WithTx(ctx, fn)).To(Succeed())
}

func (f *fixture) createFolder(ctx context.Context, parent resource.ID) resource.ID {
	GinkgoHelper()
	g := group.Group{
		Name:   UniqueChannelName(),
		Scope:  resource.TypeChannel,
		Parent: &parent,
	}
	f.write(ctx, func(tx gorp.Tx) error {
		return f.services.Group.NewWriter(tx).Create(ctx, &g)
	})
	return g.ResourceID()
}

func (f *fixture) createProject(ctx context.Context) resource.ID {
	GinkgoHelper()
	p := project.Project{Name: UniqueChannelName()}
	f.write(ctx, func(tx gorp.Tx) error {
		return f.projects.NewWriter(tx).Create(ctx, &p)
	})
	return p.ResourceID()
}

// createChannel creates a channel in parent, a folder or a project, with one sample for
// each hour of the last days before now.
func (f *fixture) createChannel(
	ctx context.Context, parent *resource.ID, days int,
) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{Handle: UniqueChannelName(), DataType: telem.Int64T}
	if parent != nil {
		key := MustSucceed(resource.ParseUUIDKey(*parent))
		if parent.Type == resource.TypeProject {
			ch.Project = &key
		} else {
			ch.Group = &key
		}
	}
	f.write(ctx, func(tx gorp.Tx) error {
		return f.services.Channel.NewWriter(tx).Create(ctx, &ch)
	})
	if days == 0 {
		return ch
	}
	w := f.openWriter(ctx, ch, f.ago(float64(days)), framer.WriterModePersistStream)
	f.record(w, ch, f.ago(float64(days)), 24*days)
	Expect(w.Close()).To(Succeed())
	return ch
}

func (f *fixture) openWriter(
	ctx context.Context,
	ch channel.Channel,
	start telem.TimeStamp,
	mode framer.WriterMode,
) *framer.Writer {
	GinkgoHelper()
	return MustSucceed(f.cfg.Framer.OpenWriter(
		context.WithoutCancel(ctx),
		framer.WriterConfig{
			Start:            start,
			Keys:             channel.Keys{ch.Key()},
			Mode:             mode,
			ControlSubject:   control.Subject{Name: "Recorder"},
			EnableAutoCommit: new(true),
			// A delete leaves each sample of a recording that is not yet safe on disk.
			AutoIndexPersistInterval: framer.AlwaysIndexPersistOnAutoCommit,
		},
	))
}

// record writes one sample of ch for each of the hours that follow start.
func (f *fixture) record(
	w *framer.Writer, ch channel.Channel, start telem.TimeStamp, hours int,
) {
	GinkgoHelper()
	var (
		values = make([]int64, hours)
		stamps = make([]telem.TimeStamp, hours)
	)
	for i := range stamps {
		stamps[i] = start.Add(telem.TimeSpan(i) * telem.Hour)
		values[i] = int64(i)
	}
	Expect(MustSucceed(w.Write(frame.NewMulti(
		channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
		[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
	)))).To(BeTrue())
}

func (f *fixture) createRange(
	ctx context.Context, tr telem.TimeRange, labels ...label.Key,
) ranger.Range {
	GinkgoHelper()
	r := ranger.Range{Name: "Hot fire", TimeRange: tr, Labels: labels}
	f.write(ctx, func(tx gorp.Tx) error {
		return f.cfg.Ranger.NewWriter(tx).Create(ctx, &r)
	})
	return r
}

func (f *fixture) createLabel(ctx context.Context, name string) label.Key {
	GinkgoHelper()
	l := label.Label{Name: name, Color: color.Ref{Variant: color.FixedRef{
		Value: MustSucceed(xcolor.Parse("#ff0000")),
	}}}
	f.write(ctx, func(tx gorp.Tx) error {
		return f.services.Label.NewWriter(tx).Create(ctx, &l)
	})
	return l.Key
}

// createRules creates rules and returns their keys.
func (f *fixture) createRules(
	ctx context.Context, rules ...retention.Rule,
) []retention.Key {
	GinkgoHelper()
	f.write(ctx, func(tx gorp.Tx) error {
		return f.cfg.Retention.NewWriter(tx).CreateMany(ctx, &rules)
	})
	return lo.Map(rules, func(r retention.Rule, _ int) retention.Key { return r.Key })
}

// ago returns the time that is days before now.
func (f *fixture) ago(days float64) telem.TimeStamp {
	return f.now.Add(-telem.TimeSpan(days * float64(day)))
}

func (f *fixture) sizeOf(
	ctx context.Context, tr telem.TimeRange, channels ...channel.Channel,
) telem.Size {
	GinkgoHelper()
	return MustSucceed(f.cfg.Framer.PreviewDelete(
		ctx, channel.KeysFromChannels(channels), tr, nil, nil,
	)).Size
}

func upTo(end telem.TimeStamp) telem.TimeRange { return telem.TimeStampMin.Range(end) }
