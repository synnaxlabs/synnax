// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rack

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// SuspectHandler copies the outage of a rack onto what the rack runs. When it returns
// an error, the monitor calls it again with the same outage on the next health check.
type SuspectHandler = func(ctx context.Context, outage Outage) error

// Outage is the status of a rack that stopped reporting, as a SuspectHandler gets it.
type Outage struct {
	Status
	// seen holds the time on the last status of each task and placed record that the
	// monitor saw before the copy started.
	seen map[status.Key]telem.TimeStamp
}

// Reported returns true when the status with key and time at, of a task or of a record
// placed in a rack, is not one that the monitor saw before the copy started. Such a
// status is a report from the Driver after the outage, so the copy must keep it.
func (o Outage) Reported(key status.Key, at telem.TimeStamp) bool {
	seen, ok := o.seen[key]
	return !ok || seen != at
}

type rackState struct {
	lastUpdated telem.TimeStamp
	// statusTime is the time on the last status seen since the Core started, or on the
	// outage being written. A write that keeps it, such as a rename, is not a report
	// from the rack.
	statusTime telem.TimeStamp
	// outage is set from the write of an outage until the Driver reports again, so each
	// outage is written once.
	outage *Status
	// starting is set from a report that the Driver starts until a report that it runs.
	// Only the first of these reports is a sign of life, so a Driver that crashes on
	// each start has an outage.
	starting bool
	// replacedAt is when a report that the Driver starts replaced the written outage,
	// or zero. The outage is written again after an interval of silence.
	replacedAt telem.TimeStamp
	// pending holds the keys of the handlers that have not copied the outage.
	pending set.Set[int]
}

type monitor struct {
	svc                      *Service
	disconnectStatusObserver observe.Disconnect
	alamos.Instrumentation
	mu struct {
		racks map[Key]rackState
		// statusTimes holds the time on the last status seen for each task and each
		// record placed in a rack.
		statusTimes map[status.Key]telem.TimeStamp
		handlers    map[int]SuspectHandler
		nextHandler int
		sync.Mutex
	}
}

// onSuspect calls handler for each outage written after the call, until the returned
// function removes it.
func (m *monitor) onSuspect(handler SuspectHandler) observe.Disconnect {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := m.mu.nextHandler
	m.mu.nextHandler++
	m.mu.handlers[key] = handler
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.mu.handlers, key)
	}
}

func (m *monitor) Close() error {
	m.disconnectStatusObserver()
	return nil
}

// run checks the health of the racks on each health check interval until ctx ends.
func (m *monitor) run(ctx context.Context) {
	ticker := time.NewTicker(m.svc.HealthCheckInterval.Duration())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		// An error from a stop in the middle of a check is not a failure.
		if err := m.checkAlive(ctx); err != nil && ctx.Err() == nil {
			m.L.Error("failed to check alive status", zap.Error(err))
		}
	}
}

func (m *monitor) checkAlive(ctx context.Context) error {
	err := m.writeOutages(ctx)
	m.copyOutages(ctx)
	return err
}

func (m *monitor) writeOutages(ctx context.Context) error {
	m.L.Debug("checking health of racks")
	stale := m.staleRacks()
	if len(stale) == 0 {
		return nil
	}
	var (
		now         = m.svc.Now()
		statuses    []Status
		owners      []Key
		lastUpdated = make(map[Key]telem.TimeStamp, len(stale))
		replacedAt  = make(map[Key]telem.TimeStamp, len(stale))
		statusTimes = make(map[Key]telem.TimeStamp, len(stale))
	)
	// One status of a rack that is gone fails the whole write, so the transaction that
	// writes the outages also reads the racks.
	err := m.svc.DB.WithTx(ctx, func(tx gorp.Tx) error {
		racks := make([]Rack, 0, len(stale))
		if err := m.svc.NewRetrieve().
			Where(MatchKeys(stale...)).
			Entries(&racks).
			Exec(ctx, tx); errors.Skip(err, query.ErrNotFound) != nil {
			return err
		}
		m.mu.Lock()
		// A rack that is gone needs no health check.
		for _, k := range stale {
			if !slices.ContainsFunc(racks, func(r Rack) bool { return r.Key == k }) {
				delete(m.mu.racks, k)
			}
		}
		for _, r := range racks {
			state := m.mu.racks[r.Key]
			if !m.outageDue(state, now) {
				continue
			}
			lastUpdated[r.Key] = state.lastUpdated
			replacedAt[r.Key] = state.replacedAt
			owners = append(owners, r.Key)
			statusTimes[r.Key] = state.statusTime
			// A rename can commit after the outage and notify first. Its older status
			// time must already differ, so it counts as a report and the outage is
			// written again.
			state.statusTime = state.lastUpdated
			m.mu.racks[r.Key] = state
			statuses = append(statuses, m.outageStatus(r, state, now))
		}
		m.mu.Unlock()
		if len(statuses) == 0 {
			return nil
		}
		return m.svc.Status.NewWriter(tx).SetMany(ctx, &statuses)
	})
	return m.commitOutages(
		err, statuses, owners, lastUpdated, replacedAt, statusTimes,
	)
}

// commitOutages records the result err of writing statuses, the outages of owners. On
// an error, it restores the status time of each rack whose report did not change.
func (m *monitor) commitOutages(
	err error,
	statuses []Status,
	owners []Key,
	lastUpdated, replacedAt, statusTimes map[Key]telem.TimeStamp,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		for k, statusTime := range statusTimes {
			if state, ok := m.mu.racks[k]; ok && state.lastUpdated == lastUpdated[k] {
				state.statusTime = statusTime
				m.mu.racks[k] = state
			}
		}
		return err
	}
	for i, k := range owners {
		// A Driver report that landed during the write starts a new period.
		if state, ok := m.mu.racks[k]; ok && state.lastUpdated == lastUpdated[k] {
			// The handlers already have an outage that is written again.
			if state.outage == nil {
				state.pending = set.New(slices.Collect(maps.Keys(m.mu.handlers))...)
			}
			state.outage = &statuses[i]
			if state.replacedAt == replacedAt[k] {
				state.replacedAt = 0
			}
			m.mu.racks[k] = state
		}
	}
	return nil
}

// staleRacks returns the keys of the racks whose outage is due.
func (m *monitor) staleRacks() []Key {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.svc.Now()
	var stale []Key
	for k, state := range m.mu.racks {
		if m.outageDue(state, now) {
			stale = append(stale, k)
		}
	}
	return stale
}

func (m *monitor) outageStatus(r Rack, state rackState, now telem.TimeStamp) Status {
	stat := Status{
		Owner: new(r.ResourceID()),
		Name:  r.Name,
		Time:  state.lastUpdated,
	}
	if m.svc.EmbeddedDriverDisabled && r.Key == m.svc.EmbeddedKey {
		stat.Variant = status.VariantDisabled
		stat.Message = "Driver disabled"
		stat.Description = "The Core runs without its embedded Driver, because it " +
			"started with --no-driver or was built without the Driver."
		return stat
	}
	m.L.Warn(
		"Driver not running",
		zap.String("rack", r.Name),
		zap.Stringer("time_since_alive", telem.TimeSpan(now-state.lastUpdated)),
	)
	stat.Variant = status.VariantWarning
	stat.Message = "Driver not running"
	stat.Description = fmt.Sprintf(
		"The Core has not heard from the Driver on %s. Check that the Driver is "+
			"running and can reach the Core.",
		r.Name,
	)
	return stat
}

// copyOutages calls each handler that has not copied the outage of a rack. A handler
// that succeeds is not called again for that outage.
func (m *monitor) copyOutages(ctx context.Context) {
	type copyJob struct {
		rack     Key
		outage   *Status
		handlers map[int]SuspectHandler
	}
	m.mu.Lock()
	// A report can commit before a handler opens its transaction and reach the monitor
	// after it, so each handler compares the statuses it reads with this copy.
	seen := maps.Clone(m.mu.statusTimes)
	var jobs []copyJob
	for k, state := range m.mu.racks {
		if len(state.pending) == 0 {
			continue
		}
		job := copyJob{
			rack:     k,
			outage:   state.outage,
			handlers: make(map[int]SuspectHandler),
		}
		for h := range state.pending {
			if handler, ok := m.mu.handlers[h]; ok {
				job.handlers[h] = handler
			} else {
				state.pending.Remove(h)
			}
		}
		jobs = append(jobs, job)
	}
	m.mu.Unlock()
	for _, job := range jobs {
		var copied []int
		for h, handler := range job.handlers {
			outage := Outage{Status: *job.outage, seen: seen}
			if err := handler(ctx, outage); err != nil {
				m.L.Error(
					"failed to copy rack outage",
					zap.String("rack", job.outage.Name),
					zap.Error(err),
				)
				continue
			}
			copied = append(copied, h)
		}
		m.mu.Lock()
		// A report during the copy ends the outage. A later outage has its own copies.
		if state := m.mu.racks[job.rack]; state.outage == job.outage {
			state.pending.Remove(copied...)
		}
		m.mu.Unlock()
	}
}

// outageDue returns true when a rack has been silent for a health check interval and
// its status does not show the outage.
func (m *monitor) outageDue(state rackState, now telem.TimeStamp) bool {
	silentSince := state.lastUpdated
	if state.outage != nil {
		if state.replacedAt == 0 {
			return false
		}
		silentSince = state.replacedAt
	}
	return telem.TimeSpan(now-silentSince) >= m.svc.HealthCheckInterval
}

func (m *monitor) handleChange(
	ctx context.Context,
	t gorp.TxReader[status.Key, *status.Status[any]],
) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for ch := range t {
		if ch.Kind == gorp.ChangeDelete {
			delete(m.mu.statusTimes, ch.Key)
			continue
		}
		owner := ch.Value.Owner
		if owner == nil {
			continue
		}
		switch owner.Type {
		case resource.TypeRack:
			m.handleRackStatus(*owner, *ch.Value)
		case resource.TypeTask:
			m.handleTaskStatus(ch.Key, *ch.Value)
		case resource.TypeArc, resource.TypeBuiltin, resource.TypeChannel,
			resource.TypeDevice, resource.TypeFramer, resource.TypeGroup,
			resource.TypeLabel, resource.TypeLineplot, resource.TypeLog,
			resource.TypeNode, resource.TypePanel, resource.TypePolicy,
			resource.TypeProject, resource.TypeRange, resource.TypeRole,
			resource.TypeSchematic, resource.TypeSchematicSymbol,
			resource.TypeStatus, resource.TypeTable, resource.TypeUser,
			resource.TypeVideo, resource.TypeView,
			resource.TypeEtherCATMaster, resource.TypeEtherCATSlave,
			resource.TypeHTTPServer, resource.TypeLabjackDevice,
			resource.TypeModbusServer, resource.TypeNIChassis, resource.TypeNIDevice,
			resource.TypeOPCUAServer, resource.TypeArcFolder, resource.TypeSecret,
			resource.TypeCertificate, resource.TypeColor, resource.TypeICD,
			resource.TypeCommit, resource.TypeCoreLink, resource.TypeSiftEnvironment,
			resource.TypeGitRemote, resource.TypeRetentionRule,
			resource.TypeReplicationRule, resource.TypeReplicationDestination,
			resource.TypeReplicationPolicy,
			resource.TypeEnumeration,
			resource.TypeScale,
			resource.TypeTextStyle,
			resource.TypeMqttBroker,
			resource.TypeKafkaCluster,
			resource.TypeTCPServer,
			resource.TypeUDPSocket,
			resource.TypeSerialPort,
			resource.TypeCANBus,
			resource.TypeWebsocketServer,
			resource.TypeLogixController,
			resource.TypeRTSPCamera,
			resource.TypeCalculation:
			m.mu.statusTimes[ch.Key] = ch.Value.Time
		default:
			m.L.Warn(
				"status has an owner of unknown type",
				zap.String("type", string(owner.Type)),
			)
		}
	}
}

func (m *monitor) handleRackStatus(owner resource.ID, stat status.Status[any]) {
	key, err := KeyFromResourceID(owner)
	if err != nil {
		m.L.Error("failed to decode status owner", zap.Error(err))
		return
	}
	running := storedDetails(stat.Details).Running
	starts := !running && stat.Variant == status.VariantLoading
	state, known := m.mu.racks[key]
	reported := stat.Time != state.statusTime
	if !known || (reported && (running || (starts && !state.starting))) {
		state = rackState{lastUpdated: m.svc.Now()}
	} else if reported && starts && state.outage != nil {
		state.replacedAt = m.svc.Now()
	}
	state.starting = !running && (starts || state.starting)
	state.statusTime = stat.Time
	m.mu.racks[key] = state
}

// handleTaskStatus counts a new running task status as a report from the rack that
// runs the task, so it ends an outage of the rack. A Driver that reconnects reports its
// tasks before its first heartbeat. A write that keeps the time of the last status
// seen, such as a rename, is not a report.
func (m *monitor) handleTaskStatus(key status.Key, stat status.Status[any]) {
	prev, seen := m.mu.statusTimes[key]
	m.mu.statusTimes[key] = stat.Time
	if seen && prev == stat.Time {
		return
	}
	fields, ok := stat.Details.(map[string]any)
	if !ok {
		return
	}
	if running, ok := fields["running"].(bool); !ok || !running {
		return
	}
	// Details are stored as JSON, so every number decodes as a float64.
	rack, ok := fields["rack"].(float64)
	if !ok {
		return
	}
	state, known := m.mu.racks[Key(rack)]
	if !known {
		return
	}
	m.mu.racks[Key(rack)] = rackState{
		lastUpdated: m.svc.Now(),
		statusTime:  state.statusTime,
	}
}

// openMonitor watches the health of every stored rack. While run runs, a rack that
// sends no status within one health check interval is marked as not running, even when
// its stored status is healthy.
func openMonitor(
	ctx context.Context,
	ins alamos.Instrumentation,
	svc *Service,
) (*monitor, error) {
	var (
		racks         []Rack
		ownedStatuses []status.Status[any]
	)
	if err := svc.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		if err := svc.NewRetrieve().Entries(&racks).Exec(ctx, snap); err != nil {
			return err
		}
		return svc.Status.NewRetrieve[any]().
			Where(status.Match(func(
				_ gorp.Context,
				_ status.Retrieve[any],
				s *status.Status[any],
			) (bool, error) {
				return s.Owner != nil && s.Owner.Type != resource.TypeRack, nil
			})).
			Entries(&ownedStatuses).
			Exec(ctx, snap)
	}); err != nil {
		return nil, err
	}
	obs := svc.Status.Observe()
	s := &monitor{Instrumentation: ins, svc: svc}
	now := svc.Now()
	s.mu.racks = make(map[Key]rackState, len(racks))
	// A status stored before the Core started is one the monitor has seen, so an
	// outage copies it.
	s.mu.statusTimes = make(map[status.Key]telem.TimeStamp, len(ownedStatuses))
	for _, stat := range ownedStatuses {
		s.mu.statusTimes[stat.Key] = stat.Time
	}
	s.mu.handlers = make(map[int]SuspectHandler)
	for _, r := range racks {
		s.mu.racks[r.Key] = rackState{lastUpdated: now}
	}
	s.disconnectStatusObserver = obs.OnChange(s.handleChange)
	return s, nil
}
