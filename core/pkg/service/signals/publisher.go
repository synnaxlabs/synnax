// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package signals

import (
	"context"
	"io"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/confluence/plumber"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// Change is one sample that PublishFromObservable writes to the set channel, or to the
// delete channel when Deleted is true.
type Change struct {
	// Sample is the sample, encoded for the data type of its channel.
	Sample []byte
	// Deleted is true when the sample belongs to the delete channel.
	Deleted bool
}

// ObservablePublisherConfig is the configuration for opening a Signals pipeline that
// subscribes to the provided observable and writes changes to the provided channels.
// Prefer PublishTable for the changes of a Gorp table.
type ObservablePublisherConfig struct {
	// Observable is the observable used to subscribe to changes.
	//
	// [REQUIRED]
	Observable observe.Observable[[]Change]
	// Name is an optional name for the Signals pipeline, used for debugging purposes.
	//
	// [OPTIONAL]
	Name string
	// SetChannel is the channel used to propagate set operations. Only Name and
	// DataType need to be provided. The config will automatically set Leaseholder to
	// Free and Virtual to true. Leave Name empty to disable the set channel; in that
	// case sets from the observable are dropped.
	SetChannel channel.Channel
	// DeleteChannel is the channel used to propagate delete operations. Only Name and
	// DataType need to be provided. The config will automatically set Leaseholder to
	// Free and Virtual to true. Leave Name empty to disable the delete channel; in that
	// case deletes from the observable are dropped.
	DeleteChannel channel.Channel
}

var _ config.Config[ObservablePublisherConfig] = ObservablePublisherConfig{}

const (
	nonVirtual = "Signals can only work with virtual free channels. Received false for %s"
	nonFree    = "Signals can only work with free channels. Received leaseholder %s that is not equal to Free"
)

// requestBufferSize keeps an observable's handler from blocking on send. Handlers run
// inline under the caller's locks, where a stalled send spreads back into the caller.
const requestBufferSize = 300

// Validate implements config.Config.
func (c ObservablePublisherConfig) Validate() error {
	v := validate.New("signals.observable_publisher_config")
	v.Ternary(
		"channels",
		c.SetChannel.Name == "" && c.DeleteChannel.Name == "",
		"at least one of set_channel or delete_channel must be provided",
	)
	if c.SetChannel.Name != "" {
		v.Ternaryf(
			"set_channel.leaseholder",
			!c.SetChannel.Free(),
			nonFree,
			c.SetChannel.Leaseholder,
		)
		v.Ternaryf(
			"set_channel.virtual", !c.SetChannel.Virtual, nonVirtual, c.SetChannel.Name,
		)
	}
	if c.DeleteChannel.Name != "" {
		v.Ternaryf(
			"delete_channel.leaseholder",
			!c.DeleteChannel.Free(),
			nonFree,
			c.DeleteChannel.Leaseholder,
		)
		v.Ternaryf(
			"delete_channel.virtual",
			!c.DeleteChannel.Virtual,
			nonVirtual,
			c.DeleteChannel.Name,
		)
	}
	v.NotNil("observable", c.Observable)
	return v.Error()
}

// Override implements config.Config.
func (c ObservablePublisherConfig) Override(
	other ObservablePublisherConfig,
) ObservablePublisherConfig {
	c.Name = override.If(c.Name, other.Name, c.Name == "")
	c.SetChannel = override.If(c.SetChannel, other.SetChannel, c.SetChannel.Name == "")
	c.DeleteChannel = override.If(
		c.DeleteChannel, other.DeleteChannel, c.DeleteChannel.Name == "",
	)
	c.Observable = override.Nil(c.Observable, other.Observable)
	if c.SetChannel.Name != "" {
		c.SetChannel.Virtual = true
		c.SetChannel.Leaseholder = node.KeyFree
	}
	if c.DeleteChannel.Name != "" {
		c.DeleteChannel.Virtual = true
		c.DeleteChannel.Leaseholder = node.KeyFree
	}
	return c
}

// PublishFromObservable opens a new Signals pipeline that subscribes to the configured
// ObservableSubscriber and writes changes to the configured channels. The returned
// io.Closer can be used to close the pipeline when done.
func (p *Provider) PublishFromObservable(
	ctx context.Context,
	cfgs ...ObservablePublisherConfig,
) (io.Closer, error) {
	cfg, err := config.New(ObservablePublisherConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	setEnabled := cfg.SetChannel.Name != ""
	channels, err := p.createChannels(ctx, &cfg)
	if err != nil {
		return nil, err
	}
	keys := channel.KeysFromChannels(channels)
	w, err := p.cfg.Framer.NewStreamWriter(ctx, framer.WriterConfig{
		ControlSubject: control.Subject{Name: "Signals"},
		Keys:           keys,
		Start:          telem.Now(),
		Authorities:    []control.Authority{255},
	})
	if err != nil {
		return nil, err
	}
	t := &confluence.ObservableTransformPublisher[[]Change, framer.WriterRequest]{
		Instrumentation: p.cfg.Instrumentation,
		Observable:      cfg.Observable,
		Transform:       encodeChanges(cfg.SetChannel, cfg.DeleteChannel),
	}
	pl := plumber.New()
	pl.SetSource("source", t)
	pl.SetSegment("writer", w)
	responses := &confluence.UnarySink[framer.WriterResponse]{
		Sink: func(_ context.Context, value framer.WriterResponse) error {
			p.cfg.L.Error("unexpected writer response", zap.Int("seqNum", value.SeqNum))
			return nil
		},
	}
	pl.SetSink("responses", responses)
	pl.MustConnect[framer.WriterRequest]("source", "writer", requestBufferSize)
	pl.MustConnect[framer.WriterResponse]("writer", "responses", 10)
	name := cfg.Name
	if name == "" {
		if setEnabled {
			name = cfg.SetChannel.Name
		} else {
			name = cfg.DeleteChannel.Name
		}
	}
	sCtx, cancel := signal.Isolated(signal.WithInstrumentation(p.cfg.Child(name)))
	pl.Flow(
		sCtx,
		confluence.CloseOutputInletsOnExit(),
		confluence.RecoverWithErrOnPanic(),
	)
	return signal.NewHardShutdown(sCtx, cancel), nil
}

// createChannels creates the set and delete channels that cfg names, retrieving any
// that already exist by name, and binds the stored channels back into cfg.
func (p *Provider) createChannels(
	ctx context.Context,
	cfg *ObservablePublisherConfig,
) ([]channel.Channel, error) {
	var channels []channel.Channel
	if cfg.SetChannel.Name != "" {
		channels = append(channels, cfg.SetChannel)
	}
	if cfg.DeleteChannel.Name != "" {
		channels = append(channels, cfg.DeleteChannel)
	}
	if err := p.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return p.cfg.Channel.NewWriter(tx).CreateMany(
			ctx,
			&channels,
			channel.RetrieveIfNameExists(),
			channel.OverwriteIfNameExistsAndDifferentProperties(),
		)
	}); err != nil {
		return nil, err
	}
	for _, ch := range channels {
		switch ch.Name {
		case cfg.SetChannel.Name:
			cfg.SetChannel = ch
		case cfg.DeleteChannel.Name:
			cfg.DeleteChannel = ch
		}
	}
	return channels, nil
}

// encodeChanges returns a transform that encodes changes as a write to set and del. It
// drops the changes for a channel with an empty name.
func encodeChanges(
	set, del channel.Channel,
) func(context.Context, []Change) (framer.WriterRequest, bool, error) {
	setEnabled := set.Name != ""
	deleteEnabled := del.Name != ""
	return func(_ context.Context, changes []Change) (framer.WriterRequest, bool, error) {
		if len(changes) == 0 {
			return framer.WriterRequest{}, false, nil
		}
		var (
			frame   framer.Frame
			sets    = telem.Series{DataType: set.DataType}
			deletes = telem.Series{DataType: del.DataType}
		)
		for _, ch := range changes {
			if ch.Deleted {
				if deleteEnabled {
					deletes.Data = append(deletes.Data, ch.Sample...)
				}
			} else if setEnabled {
				sets.Data = append(sets.Data, ch.Sample...)
			}
		}
		if len(sets.Data) > 0 {
			frame = frame.Append(set.Key(), sets)
		}
		if len(deletes.Data) > 0 {
			frame = frame.Append(del.Key(), deletes)
		}
		if len(sets.Data) == 0 && len(deletes.Data) == 0 {
			return framer.WriterRequest{}, false, nil
		}
		return framer.WriterRequest{
			Command: framer.WriterCommandWrite,
			Frame:   frame,
		}, true, nil
	}
}
