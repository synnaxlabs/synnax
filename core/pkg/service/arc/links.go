// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc

import (
	"encoding/json/v2"
	"reflect"

	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
)

// prepareExport replaces each channel input of a graph Arc's nodes that holds a
// channel key with that key, so that the channel link options of an export write it as
// a path. A null input exports as no channel. So does an input that holds text, which
// cannot compile, because a file reads text there as a path. An input that holds a
// number that is no channel key cannot compile either, and exports as the Arc stores
// it.
func (s *Service) prepareExport(a *Arc) {
	s.mapChannelInputs(a, func(_, _ string, v any) any {
		if v == nil || reflect.ValueOf(v).Kind() == reflect.String {
			return channel.Key(0)
		}
		if k, ok := numberKey(v); ok {
			return channel.Key(k)
		}
		return v
	})
}

// numberKey returns the channel key that v holds when v is a number in the range of a
// channel key.
func numberKey(v any) (uint32, bool) {
	if !isNumber(reflect.ValueOf(v).Kind()) {
		return 0, false
	}
	return graph.ChannelKey(v)
}

// isNumber reports whether kind is the kind of a Go number.
func isNumber(kind reflect.Kind) bool {
	switch kind {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	default:
		return false
	}
}

// readChannelInputs decodes each channel input of a graph Arc's nodes that holds a
// channel link with opts, so that the channel link options of an import read text as a
// path and a channel key as a raw key. A null input reads as no channel. An input that
// holds another number stays as the file holds it, as it was before links had paths.
func (s *Service) readChannelInputs(a *Arc, opts []json.Options) error {
	var err error
	s.mapChannelInputs(a, func(node, input string, v any) any {
		if err != nil {
			return v
		}
		if v == nil {
			return channel.Key(0)
		}
		if _, ok := numberKey(v); !ok && reflect.ValueOf(v).Kind() != reflect.String {
			return v
		}
		var (
			b []byte
			k channel.Key
		)
		if b, err = json.Marshal(v); err == nil {
			err = json.Unmarshal(b, &k, opts...)
		}
		if err != nil {
			err = errors.Wrapf(err, "input %s of node %s", input, node)
			return v
		}
		return k
	})
	return err
}

// mapChannelInputs replaces each channel input of a graph Arc's nodes with f of the
// node, the input, and its value, in place, so a must own its node inputs. A node's
// function is a function of the graph or a standard flow function, as the channel
// references read it, so a channel name never shadows a function.
func (s *Service) mapChannelInputs(a *Arc, f func(node, input string, v any) any) {
	src, ok := a.Base().Source.Variant.(GraphSource)
	if !ok {
		return
	}
	s.params().eachNodeParam(
		src.Graph,
		func(node string, inputs msgpack.EncodedJSON, p types.Param) {
			inputs[p.Name] = f(node, p.Name, inputs[p.Name])
		},
	)
}
