// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver

import (
	"context"
	"encoding/json/v2"
	"sync"
	"time"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

// Scanner is the integration half of a ScanTask, which checks resources of type R.
type Scanner[R any] interface {
	// Check reports whether r is reachable. It must return when ctx is cancelled.
	Check(ctx context.Context, r R) error
	// Exec runs a command other than start and stop, such as a connection test, and
	// returns the data that answers it. The data answers the command even when the
	// error is not nil. It returns ErrUnsupportedCommand for a command it does not
	// know. The task runs one Exec at a time, apart from the command loop of the
	// driver, and cancels ctx when the task stops.
	Exec(ctx context.Context, cmd task.Command) (msgpack.EncodedJSON, error)
}

// replyLimit is the most bytes of JSON in the answer to a command. The task stores an
// answer in its status, and every observer of statuses receives it.
const replyLimit = 1 << 20

// Fit returns the items of lists that fit in an answer of 1 MiB of JSON beside rest,
// the part of the answer that holds no items. It takes one item of each list in turn,
// so that each list keeps a fair share. Each list keeps its items up to the first that
// does not fit. It reports whether it left out any item.
func Fit[T any](rest any, lists [][]T) ([][]T, bool, error) {
	encoded, err := json.Marshal(rest)
	if err != nil {
		return nil, false, err
	}
	var (
		kept      = make([][]T, len(lists))
		stopped   = make([]bool, len(lists))
		size      = len(encoded)
		truncated bool
	)
	for i := range kept {
		kept[i] = []T{}
	}
	for round := 0; ; round++ {
		more := false
		for i, list := range lists {
			if round >= len(list) || stopped[i] {
				continue
			}
			more = true
			encoded, err := json.Marshal(list[round])
			if err != nil {
				return nil, false, err
			}
			// The comma that separates items takes one byte.
			if size+len(encoded)+1 > replyLimit {
				truncated, stopped[i] = true, true
				continue
			}
			size += len(encoded) + 1
			kept[i] = append(kept[i], list[round])
		}
		if !more {
			return kept, truncated, nil
		}
	}
}

// Resource is a stored resource that a ScanTask checks.
type Resource[K gorp.Key] interface {
	gorp.Entry[K]
	ResourceID() resource.ID
}

// Resources gives a ScanTask the stored resources of type R that it checks, and the
// status details D of each.
type Resources[K gorp.Key, R Resource[K], D any] struct {
	// Observe reports changes to stored resources.
	Observe observe.Observable[gorp.TxReader[K, R]]
	// Retrieve returns the resources that the task checks.
	Retrieve func(context.Context, gorp.Snapshot) ([]R, error)
	// Owns reports whether the task checks r.
	Owns func(r R) bool
	// Name returns the name of r.
	Name func(r R) string
	// Details returns the status details of r. connected is true when r passed its
	// last check.
	Details func(r R, connected bool) D
	// Connected returns whether details record a passed check.
	Connected func(details D) bool
}

// DeviceScanTaskConfig is the configuration of a ScanTask that checks devices.
type DeviceScanTaskConfig = ScanTaskConfig[
	device.Key,
	device.Device,
	device.StatusDetails,
]

// DeviceResources returns the Resources of the devices of deviceMake on rackKey.
func DeviceResources(
	devices *device.Service,
	deviceMake string,
	rackKey rack.Key,
) Resources[device.Key, device.Device, device.StatusDetails] {
	return Resources[device.Key, device.Device, device.StatusDetails]{
		Observe: devices.Observe(),
		Retrieve: func(ctx context.Context, snap gorp.Snapshot) ([]device.Device, error) {
			var devs []device.Device
			err := devices.NewRetrieve().
				Where(device.And(
					device.MatchMakes(deviceMake),
					device.MatchRacks(rackKey),
				)).
				Entries(&devs).
				Exec(ctx, snap)
			return devs, err
		},
		Owns: func(d device.Device) bool {
			return d.Make == deviceMake && d.Rack == rackKey
		},
		Name: func(d device.Device) string { return d.Name },
		Details: func(d device.Device, connected bool) device.StatusDetails {
			return device.StatusDetails{Rack: d.Rack, Connected: connected}
		},
		Connected: func(d device.StatusDetails) bool { return d.Connected },
	}
}

// ScanTaskConfig is the configuration for a ScanTask that checks resources of type R,
// keyed by K, with status details D.
type ScanTaskConfig[K gorp.Key, R Resource[K], D any] struct {
	// Scanner checks resources and runs commands.
	//
	// [REQUIRED]
	Scanner Scanner[R]
	// DB holds the resources that the task scans, and stores statuses.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status writes the statuses of the task and of its resources.
	//
	// [REQUIRED]
	Status *status.Service
	// Resources retrieves and observes the resources to check.
	//
	// [REQUIRED]
	Resources Resources[K, R, D]
	alamos.Instrumentation
	// ReachableMessage is the status message of a resource that passes its check.
	//
	// [REQUIRED]
	ReachableMessage string
	// UnreachableMessage is the status message of a resource that fails its check. The
	// error of the check is the status description.
	//
	// [REQUIRED]
	UnreachableMessage string
	// Task is the stored task this instance runs.
	//
	// [REQUIRED]
	Task task.Task
	// Interval is the time between checks.
	//
	// [OPTIONAL] - Defaults to 5s.
	Interval time.Duration
	// CheckTimeout is the time limit of one round of checks. A round that takes longer
	// than Interval delays the next round.
	//
	// [OPTIONAL] - Defaults to 5s.
	CheckTimeout time.Duration
}

const (
	defaultScanInterval     = 5 * time.Second
	defaultScanCheckTimeout = 5 * time.Second
)

// Override implements config.Config.
func (c ScanTaskConfig[K, R, D]) Override(
	other ScanTaskConfig[K, R, D],
) ScanTaskConfig[K, R, D] {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Scanner = override.Nil(c.Scanner, other.Scanner)
	c.DB = override.Nil(c.DB, other.DB)
	c.Status = override.Nil(c.Status, other.Status)
	c.Resources.Observe = override.Nil(c.Resources.Observe, other.Resources.Observe)
	c.Resources.Retrieve = override.Nil(c.Resources.Retrieve, other.Resources.Retrieve)
	c.Resources.Owns = override.Nil(c.Resources.Owns, other.Resources.Owns)
	c.Resources.Name = override.Nil(c.Resources.Name, other.Resources.Name)
	c.Resources.Details = override.Nil(c.Resources.Details, other.Resources.Details)
	c.Resources.Connected = override.Nil(
		c.Resources.Connected, other.Resources.Connected,
	)
	c.ReachableMessage = override.String(c.ReachableMessage, other.ReachableMessage)
	c.UnreachableMessage = override.String(
		c.UnreachableMessage, other.UnreachableMessage,
	)
	if other.Task.Key != uuid.Nil() {
		c.Task = other.Task
	}
	c.Interval = override.Numeric(c.Interval, other.Interval)
	c.CheckTimeout = override.Numeric(c.CheckTimeout, other.CheckTimeout)
	return c
}

// Validate implements config.Config.
func (c ScanTaskConfig[K, R, D]) Validate() error {
	v := validate.New("driver.scan_task")
	v.NotNil("scanner", c.Scanner)
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	v.NotNil("resources.observe", c.Resources.Observe)
	v.NotNil("resources.retrieve", c.Resources.Retrieve)
	v.NotNil("resources.owns", c.Resources.Owns)
	v.NotNil("resources.name", c.Resources.Name)
	v.NotNil("resources.details", c.Resources.Details)
	v.NotNil("resources.connected", c.Resources.Connected)
	v.NotEmptyString("reachable_message", c.ReachableMessage)
	v.NotEmptyString("unreachable_message", c.UnreachableMessage)
	v.Ternary("task", c.Task.Key == uuid.Nil(), "must have a key")
	v.Positive("interval", c.Interval)
	v.Positive("check_timeout", c.CheckTimeout)
	return v.Error()
}

// ScanTask keeps the statuses of the resources of one integration current. While it
// runs, it checks every resource it owns at a fixed interval and when such a resource
// changes. It also answers the commands of its Scanner, whether or not it runs. Safe
// for concurrent use.
type ScanTask struct {
	*Runner
	commands *Commander
}

var _ Task = (*ScanTask)(nil)

// NewScanTask validates the configuration and returns a stopped ScanTask.
func NewScanTask[K gorp.Key, R Resource[K], D any](
	cfgs ...ScanTaskConfig[K, R, D],
) (*ScanTask, error) {
	cfg, err := config.New(ScanTaskConfig[K, R, D]{
		Interval:     defaultScanInterval,
		CheckTimeout: defaultScanCheckTimeout,
	}, cfgs...)
	if err != nil {
		return nil, err
	}
	var (
		s = &resourceScan[K, R, D]{cfg: cfg}
		t = &ScanTask{}
	)
	t.Runner, err = NewRunner(RunnerConfig{
		DB:              cfg.DB,
		Status:          cfg.Status,
		Instrumentation: cfg.Instrumentation,
		Task:            cfg.Task,
		Open: func(context.Context) (func(context.Context) error, error) {
			return s.open(), nil
		},
	})
	if err != nil {
		return nil, err
	}
	s.report = t.Report
	if t.commands, err = NewCommander(CommanderConfig{
		Instrumentation: cfg.Instrumentation,
		Status:          t.status,
		Exec:            cfg.Scanner.Exec,
		Message:         "Command executed successfully",
	}); err != nil {
		return nil, err
	}
	return t, nil
}

// Exec implements Task. A command other than start and stop goes to the Scanner in the
// background, and Exec returns at once. Commands take turns in no fixed order. The
// result of the Scanner answers the command, within the time limit of ctx, which starts
// when the command gets its turn. A command that the Scanner does not support gets an
// error.
func (t *ScanTask) Exec(ctx context.Context, cmd task.Command) error {
	if cmd.Type == startCommandType || cmd.Type == stopCommandType {
		return t.Runner.Exec(ctx, cmd)
	}
	return t.commands.Exec(ctx, cmd)
}

// Run implements Task. It runs the scans of the Runner and the commands of the Scanner
// until ctx ends.
func (t *ScanTask) Run(ctx context.Context) error {
	var g errgroup.Group
	g.Go(func() error { return t.Runner.Run(ctx) })
	g.Go(func() error { return t.commands.Run(ctx) })
	return g.Wait()
}

// Stop implements Task. It also cancels the commands of the Scanner and waits for them
// to return.
func (t *ScanTask) Stop() error {
	return errors.Combine(t.Runner.Stop(), t.commands.Stop())
}

// health is the part of a resource status that a check decides.
type health struct {
	variant     status.Variant
	message     string
	description string
	connected   bool
}

// resourceScan is the part of a ScanTask that depends on the type of its resources.
type resourceScan[K gorp.Key, R Resource[K], D any] struct {
	cfg ScanTaskConfig[K, R, D]
	// report sets the status of the task after each round of checks.
	report func(ctx context.Context, message string, err error)
}

// open subscribes to resource changes before the run starts, so the subscription
// exists when Start returns.
func (t *resourceScan[K, R, D]) open() func(context.Context) error {
	changed := make(chan struct{}, 1)
	disconnect := t.cfg.Resources.Observe.OnChange(func(
		_ context.Context,
		r gorp.TxReader[K, R],
	) {
		for ch := range r {
			if ch.Kind == gorp.ChangeDelete || !t.cfg.Resources.Owns(ch.Value) {
				continue
			}
			select {
			case changed <- struct{}{}:
			default:
			}
			return
		}
	})
	return func(ctx context.Context) error {
		defer disconnect()
		return t.run(ctx, changed)
	}
}

func (t *resourceScan[K, R, D]) run(
	ctx context.Context,
	changed <-chan struct{},
) error {
	ticker := time.NewTicker(t.cfg.Interval)
	defer ticker.Stop()
	for {
		err := t.scan(ctx)
		if ctx.Err() != nil {
			err = nil
		}
		t.report(ctx, "Failed to scan for devices", err)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		case <-changed:
		}
	}
}

// scan checks every owned resource and updates each stored status that differs from
// the result. A resource write can store an older status after a scan, so the next scan
// compares against storage.
func (t *resourceScan[K, R, D]) scan(ctx context.Context) error {
	var resources []R
	if err := t.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		var err error
		resources, err = t.cfg.Resources.Retrieve(ctx, snap)
		return err
	}); err != nil {
		return err
	}
	results := t.check(ctx, resources)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	count, err := t.updateStatuses(ctx, resources, results)
	if err != nil {
		return err
	}
	if count > 0 {
		t.cfg.L.Debug("updated resource statuses", zap.Int("count", count))
	}
	return nil
}

// check checks each resource concurrently and returns the health of each, in the order
// of resources.
func (t *resourceScan[K, R, D]) check(ctx context.Context, resources []R) []health {
	results := make([]health, len(resources))
	checkCtx, cancel := context.WithTimeout(ctx, t.cfg.CheckTimeout)
	defer cancel()
	var wg sync.WaitGroup
	for i, r := range resources {
		wg.Go(func() {
			if err := t.cfg.Scanner.Check(checkCtx, r); err != nil {
				results[i] = health{
					variant:     status.VariantWarning,
					message:     t.cfg.UnreachableMessage,
					description: err.Error(),
				}
				return
			}
			results[i] = health{
				variant:   status.VariantSuccess,
				message:   t.cfg.ReachableMessage,
				connected: true,
			}
		})
	}
	wg.Wait()
	return results
}

// updateStatuses writes the status of each resource whose stored health differs from
// its result in results. It takes the name and details of each resource from storage,
// so a resource changed during the checks keeps its new fields. It returns the number
// of statuses it wrote.
func (t *resourceScan[K, R, D]) updateStatuses(
	ctx context.Context,
	checked []R,
	results []health,
) (int, error) {
	var count int
	if err := t.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		current, err := t.cfg.Resources.Retrieve(ctx, tx)
		if err != nil {
			return err
		}
		stored, err := t.storedHealth(ctx, tx, current)
		if err != nil {
			return err
		}
		byKey := make(map[K]health, len(checked))
		for i, r := range checked {
			byKey[r.GorpKey()] = results[i]
		}
		var (
			statuses = make([]status.Status[D], 0, len(current))
			now      = telem.Now()
		)
		for _, r := range current {
			// A resource with no result was created during the checks, and the next
			// scan checks it. A resource with no status lost it, and its next Create
			// restores it.
			result, wasChecked := byKey[r.GorpKey()]
			h, ok := stored[r.ResourceID()]
			if !wasChecked || !ok || h == result {
				continue
			}
			statuses = append(statuses, status.Status[D]{
				Owner:       new(r.ResourceID()),
				Name:        t.cfg.Resources.Name(r),
				Time:        now,
				Variant:     result.variant,
				Message:     result.message,
				Description: result.description,
				Details:     t.cfg.Resources.Details(r, result.connected),
			})
		}
		count = len(statuses)
		if count == 0 {
			return nil
		}
		return t.cfg.Status.NewWriter(tx).SetMany(ctx, &statuses)
	}); err != nil {
		return 0, err
	}
	return count, nil
}

// storedHealth returns the health in the stored status of each resource, by resource
// ID. A resource with no stored status has no entry.
func (t *resourceScan[K, R, D]) storedHealth(
	ctx context.Context,
	tx gorp.Tx,
	resources []R,
) (map[resource.ID]health, error) {
	owners := make([]resource.ID, len(resources))
	for i, r := range resources {
		owners[i] = r.ResourceID()
	}
	var statuses []status.Status[D]
	if err := t.cfg.Status.NewRetrieve[D]().
		Where(status.MatchOwners[D](owners...)).
		Entries(&statuses).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	stored := make(map[resource.ID]health, len(statuses))
	for _, s := range statuses {
		stored[*s.Owner] = health{
			variant:     s.Variant,
			message:     s.Message,
			description: s.Description,
			connected:   t.cfg.Resources.Connected(s.Details),
		}
	}
	return stored, nil
}
