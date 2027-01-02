// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"cmp"
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/search"
)

// Point is a place on a device where a task reads or writes a channel.
type Point struct {
	// Device is the device.
	Device resource.ID
	// Address names the place on Device in the words of its integration, such as a
	// port or a register. It is empty when Device alone names the place.
	Address string
	// Names are the other names of Address, such as the terminal of a digital line.
	Names []string
	// Channel is the key of the channel.
	Channel Key
}

// DevicePointsFunc returns the points of tasks on any of devices, as snap holds them,
// the points that a task skips included. It leaves out the points of each task whose ID
// allowed refuses. A nil allowed refuses none.
type DevicePointsFunc func(
	ctx context.Context,
	snap gorp.Snapshot,
	devices []resource.ID,
	allowed func(resource.ID) bool,
) ([]Point, error)

// SearchDevicesFunc returns the devices that allowed accepts and that match a word of
// term, as snap holds them and closest match first. A device can match by text other
// than its name, such as its handle. A nil allowed accepts every device.
type SearchDevicesFunc func(
	ctx context.Context,
	snap gorp.Snapshot,
	term string,
	allowed func(resource.ID) bool,
) ([]resource.Resource, error)

// errNoDevicePoints fails a query that needs the points of devices on a Service with no
// DevicePoints.
var errNoDevicePoints = errors.New(
	"the channel service has no source of the channels of devices",
)

// MatchDevices returns a filter for the channels that tasks read or write on any of
// devices, whether or not a subject can retrieve the tasks. A device that
// Retrieve.Allow refuses matches nothing. A query with the filter fails when the
// Service has no DevicePoints.
func MatchDevices(devices ...resource.ID) Filter {
	return func(r Retrieve) gorp.Filter[Key, *Channel] {
		return gorp.MatchKeysFunc[Key, *Channel](func(ctx gorp.Context) ([]Key, error) {
			if r.points.devicePoints == nil {
				return nil, errNoDevicePoints
			}
			readable := devices
			if allowed := r.access.allowed; allowed != nil {
				readable = lo.Filter(devices, func(id resource.ID, _ int) bool {
					return allowed(id)
				})
			}
			points, err := r.points.devicePoints(ctx, ctx.Snapshot, readable, nil)
			return lo.Map(points, func(p Point, _ int) Key { return p.Channel }), err
		})
	}
}

// ByPoint makes MatchSearch also match the channels that a task reads or writes at a
// point that the term names: each word matches the name of the device or the address,
// with no typos, and the name of the device alone does not match every word. So "daq
// left ain2" finds the channel at AIN2 of the device "DAQ left", while "daq left" finds
// only names. A name that matches as well comes first, and points that match as well
// come in the order of their addresses, AIN2 before AIN12. The query matches by no
// device and no task that Allow refuses. Call ByPoint before Where. A search fails when
// the Service has no DevicePoints or no SearchDevices.
func (r Retrieve) ByPoint() Retrieve {
	r.indexes.search = r.points.extend(r.indexes.search, r.access)
	return r
}

// SearchByPoint searches the channels as the Provider of Resources does, and matches
// them by point as Retrieve.ByPoint does. It matches by no device and no task for which
// q.Except returns true.
func (s *Service) SearchByPoint(
	ctx context.Context,
	snap gorp.Snapshot,
	q search.Query[resource.ID],
) (search.Result[resource.ID], error) {
	var a access
	if q.Except != nil {
		a.allowed = func(id resource.ID) bool { return !q.Except(id) }
	}
	return s.provider(s.points.extend(s.indexes.search, &a)).Search(ctx, snap, q)
}

// pointSource reads where tasks use channels on devices.
type pointSource struct {
	devicePoints  DevicePointsFunc
	searchDevices SearchDevicesFunc
}

// extend returns a view of index that also finds the channels at the points that a term
// names. It reads a when it searches.
func (s pointSource) extend(
	index *gorp.SearchIndex[Key, *Channel],
	a *access,
) *gorp.SearchIndex[Key, *Channel] {
	return index.Extend(func(
		ctx context.Context,
		snap gorp.Snapshot,
		term string,
	) (search.Result[Key], error) {
		return s.search(ctx, snap, term, a.allowed)
	})
}

// search returns the channels at the points that term names.
func (s pointSource) search(
	ctx context.Context,
	snap gorp.Snapshot,
	term string,
	allowed func(resource.ID) bool,
) (search.Result[Key], error) {
	if s.devicePoints == nil || s.searchDevices == nil {
		return search.Result[Key]{}, errNoDevicePoints
	}
	devices, err := s.searchDevices(ctx, snap, term, allowed)
	if err != nil {
		return search.Result[Key]{}, err
	}
	// A name that matches every word would find each channel of its device.
	devices = lo.Reject(devices, func(d resource.Resource, _ int) bool {
		return search.Matches(term, d.Name)
	})
	if len(devices) == 0 {
		return search.Result[Key]{}, nil
	}
	places := make(map[resource.ID]int, len(devices))
	ids := make([]resource.ID, len(devices))
	for i, d := range devices {
		places[d.ID], ids[i] = i, d.ID
	}
	points, err := s.devicePoints(ctx, snap, ids, allowed)
	if err != nil {
		return search.Result[Key]{}, err
	}
	// The index keeps this order among equal matches.
	slices.SortStableFunc(points, func(a, b Point) int {
		return cmp.Or(
			cmp.Compare(places[a.Device], places[b.Device]),
			cmp.Compare(len(a.Address), len(b.Address)),
			cmp.Compare(a.Address, b.Address),
		)
	})
	idx := search.New[int]()
	for i, p := range points {
		idx.SetText(i, search.Text{
			Primary:   []string{devices[places[p.Device]].Name},
			Secondary: append([]string{p.Address}, p.Names...),
		})
	}
	return search.MapKeys(
		// A port one digit off is the port of another sensor.
		idx.Search(search.Query[int]{Term: term, NoTypos: true}),
		func(i int) Key { return points[i].Channel },
	), nil
}
