// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task_test

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	httpserver "github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdtestutil "github.com/synnaxlabs/synnax/pkg/service/icd/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/labjack"
	ljdevice "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/modbus"
	modbusserver "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/ni"
	nidevice "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/opcua"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktask "github.com/synnaxlabs/synnax/pkg/service/rack/task"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// asFloat normalizes any numeric type to float64. The fixtures decode from JSON as
// float64 while stored configs decode from msgpack as sized integers, so numeric
// leaves compare by value, not type.
func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int8:
		return float64(n), true
	case int16:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint8:
		return float64(n), true
	case uint16:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint64:
		return float64(n), true
	}
	return 0, false
}

// legacyDiscarded lists the keys a rewrite drops on purpose, keyed by the task type
// whose released export carried them. The current schema has no field to hold the
// value.
var legacyDiscarded = map[string]set.Set[string]{
	// Only thermocouples ever read pos_chan, and the rewrite folds its value into the
	// port they now read from.
	"labjack_read": set.New("pos_chan"),
	// Digital channels carried a type tag with one possible value.
	"ni_digital_read":  set.New("type"),
	"ni_digital_write": set.New("type"),
	// The fields and index of each endpoint move into a message of a new ICD, and its
	// request moves into the request message, which the golden freezes.
	"http_read": set.New(
		"fields", "index", "method", "path", "headers", "query_params", "body",
	),
	// The channel and fields of each endpoint move into a message of a new ICD, and
	// its request moves into the HTTP request of that message, which the golden
	// freezes.
	"http_write": set.New(
		"channel", "fields", "method", "path", "headers", "query_params", "idempotent",
	),
	// The records of a read move into the messages of a new ICD, and its topic becomes
	// a topic of the config.
	"kafka_read": set.New("records", "topic"),
	// The channels of a write move into the messages of a new ICD, and each channel
	// gets a target that carries the topic and the record key.
	"kafka_write": set.New("channels", "record", "record_key", "topic"),
	// The first enabled index entry becomes the time node of the task, and the flag of
	// each other entry goes.
	"opc_read": set.New("use_as_index"),
	// These write tasks write no state channels, so data saving never applied.
	"modbus_write": set.New("data_saving"),
	"opc_write":    set.New("data_saving"),
}

// legacySecrets maps each task type whose import moves a plain value into a new secret
// to the config field that holds the secret's key and the field the value came in.
var legacySecrets = map[string]struct{ key, plain string }{
	"pagerduty_alert": {key: "routing_key", plain: "plain_routing_key"},
}

// legacyRekeyed lists the task types whose import rekeys each device to the key that
// the device cutover gives it.
var legacyRekeyed = set.New(
	"ethercat_read",
	"ethercat_write",
	"labjack_read",
	"labjack_write",
	"ni_analog_read",
	"ni_analog_write",
	"ni_counter_read",
	"ni_digital_read",
	"ni_digital_write",
	"modbus_read",
	"modbus_write",
	"opc_read",
	"opc_write",
)

// legacyICD describes a task type whose import moves fields into the messages of a new
// ICD, named after the task.
type legacyICD struct {
	// holders is the path of the lists in the config whose entries hold the ICD key.
	holders []string
	// rebuilt removes from a normalized config the parts that the import rebuilds
	// around the ICD.
	rebuilt func(config map[string]any)
}

// rebuiltEndpoints removes the reads of each endpoint. The import moves the fields into
// an ICD, adds the reads of a read endpoint, and disables an endpoint whose fields are
// all disabled.
func rebuiltEndpoints(config map[string]any) {
	for _, ep := range as[[]any](config["endpoints"]) {
		delete(as[map[string]any](ep), "messages")
		delete(as[map[string]any](ep), "disabled")
	}
}

// rebuiltKafka returns a rebuilt function that removes the list to which the import
// adds an entry for each record or channel.
func rebuiltKafka(list string) func(config map[string]any) {
	return func(config map[string]any) { delete(config, list) }
}

// legacyICDs holds the legacyICD of each task type whose import makes an ICD.
var legacyICDs = map[string]legacyICD{
	"http_read":  {holders: []string{"endpoints"}, rebuilt: rebuiltEndpoints},
	"http_write": {holders: []string{"endpoints"}, rebuilt: rebuiltEndpoints},
	"kafka_read": {
		holders: []string{"topics", "records"},
		rebuilt: rebuiltKafka("topics"),
	},
	"kafka_write": {holders: []string{"targets"}, rebuilt: rebuiltKafka("targets")},
}

// legacyReimportErrors holds, for each fixture whose current shape the legacy rewrite
// cannot read, the error that normalizing an unversioned copy of its stored config
// returns.
var legacyReimportErrors = map[string]string{
	"ethercat_read":      `within "/channels/0": ReadChannel: unknown type "unresolved"`,
	"ethercat_write":     `within "/channels/0": WriteChannel: unknown type "unresolved"`,
	"ni_counter_read":    `unmarshal JSON string into Go float64 within "/meas_time"`,
	"ni_counter_read_py": `unmarshal JSON string into Go float64 within "/meas_time"`,
}

// legacyVariantDiscarded lists the keys a rewrite drops on purpose from one union
// variant, keyed by the variant's type tag. It scopes a drop that legacyDiscarded
// would apply to every variant of the task type. NI-DAQmx accepts one unit for each
// of the units channels, so the schema carries no units field and the Driver passes
// the constant.
var legacyVariantDiscarded = map[string]set.Set[string]{
	// The built-in temperature sensor is not wired to a port. The Driver reads it
	// at a fixed location, so the schema carries no port.
	"ai_temp_builtin": set.New("port"),
	"ai_current":      set.New("units"),
	"ai_current_rms":  set.New("units"),
	"ai_freq_voltage": set.New("units"),
	// The spelling released Drivers accepted, renamed by the rewrite.
	"ai_frequency_voltage":  set.New("units"),
	"ai_microphone":         set.New("units"),
	"ai_resistance":         set.New("units"),
	"ai_strain_gauge":       set.New("units"),
	"ai_voltage":            set.New("units"),
	"ai_voltage_rms":        set.New("units"),
	"ai_voltage_with_excit": set.New("units"),
	"ao_current":            set.New("units"),
	"ao_voltage":            set.New("units"),
	// A function generator runs with the task and has no Synnax channels.
	"ao_func_gen": set.New(
		"cmd_channel", "state_channel", "cmd_channel_name", "state_channel_name",
	),
	// An EtherCAT entry channel reads its bit length from the slave's discovered
	// entry.
	"manual": set.New("bit_length"),
}

// The three tables below map a legacy key to where its value lands in the stored
// config. Each is consulted only when the key is absent under its own name, so a type
// that kept the legacy spelling is unaffected.

// legacyRenames maps a legacy key to the stored key holding its value.
var legacyRenames = map[string]string{
	"enabled":     "disabled",
	"data_saving": "data_saving_disabled",
	"subindex":    "sub_index",
	"cmd_key":     "cmd_channel",
	"state_key":   "state_channel",
	// HTTP read spelled the timestamp encoding differently from its write side.
	"timestamp_format": "time_format",
	// These were named for the act the Driver performs; the schema stores the state.
	"swap_bytes":              "bytes_swapped",
	"swap_words":              "words_swapped",
	"use_as_index":            "is_index",
	"use_excit_for_scaling":   "scaled_by_excitation",
	"z_index_enable":          "z_index_enabled",
	"treat_error_as_critical": "errors_critical",
	// The scale of an NI port moves into a record, which revealScales puts back.
	"custom_scale":     "scale",
	"y_intercept":      "offset",
	"pre_scaled_units": "raw_unit",
	"scaled_units":     "scaled_unit",
}

// legacyCollapsed maps a legacy key to the stored key its value folds into. The fold
// changes shape, so only the target's presence is checked.
var legacyCollapsed = map[string]string{
	"cjc_source": "cjc",
	"cjc_val":    "cjc",
	"cjc_port":   "cjc",
	"array_mode": "sampling",
	"array_size": "sampling",
	"min_val":    "range",
	"max_val":    "range",
	// The points of a scale become the bounds or the breakpoints of its curve.
	"pre_scaled_min":  "raw",
	"pre_scaled_max":  "raw",
	"scaled_min":      "scaled",
	"scaled_max":      "scaled",
	"pre_scaled_vals": "breakpoints",
	"scaled_vals":     "breakpoints",
	// The calibration of a bridge becomes its scale, and the bridge reads in the
	// electrical units of the calibration.
	"electrical_vals":       "scale",
	"electrical_units":      "units",
	"physical_vals":         "scale",
	"physical_units":        "scale",
	"first_electrical_val":  "scale",
	"second_electrical_val": "scale",
	"first_physical_val":    "scale",
	"second_physical_val":   "scale",
}

// legacyLifted maps a legacy config-level key to the list whose elements carry it in
// the stored config. NI v0 stored the analog read device at the config level; the
// rewrite copies it onto every channel.
var legacyLifted = map[string]string{"device": "channels"}

// snakeKey converts a legacy camelCase key to its snake_case stored spelling.
func snakeKey(k string) string {
	isLowerOrDigit := func(c byte) bool {
		return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
	}
	out := make([]byte, 0, len(k)+4)
	for i := range len(k) {
		c := k[i]
		if c < 'A' || c > 'Z' {
			out = append(out, c)
			continue
		}
		if i > 0 && isLowerOrDigit(k[i-1]) {
			out = append(out, '_')
		}
		out = append(out, c+('a'-'A'))
	}
	return string(out)
}

// expectNoDroppedKeys asserts that every key of the legacy fixture reaches the stored
// config, resolving the rewrites that move a value to another key. The subset check
// cannot see a key the rewrite drops: the dropped key is missing from its output and
// from the stored record alike, so both sides agree on nothing.
func expectNoDroppedKeys(path string, legacy, stored any, discarded set.Set[string]) {
	GinkgoHelper()
	switch leg := legacy.(type) {
	case map[string]any:
		// A record whose keys are data becomes a list of pairs, moving each key into
		// the value position of its own element.
		if list, ok := stored.([]any); ok {
			Expect(list).To(HaveLen(len(leg)), "%s: record lost entries", path)
			for k, v := range leg {
				el := MustBeOK(findPair(list, k))
				expectNoDroppedKeys(path+"."+k, v, el["value"], discarded)
			}
			return
		}
		act, ok := stored.(map[string]any)
		Expect(ok).To(BeTrue(), "%s: expected an object, got %T", path, stored)
		for k, v := range leg {
			// A null in a legacy file carried no value; the typed store may omit
			// the field entirely.
			if v == nil {
				continue
			}
			expectNoDroppedKey(path, k, leg, act, discarded)
		}
	case []any:
		act, ok := stored.([]any)
		Expect(ok).To(BeTrue(), "%s: expected a list, got %T", path, stored)
		Expect(act).To(HaveLen(len(leg)), "%s: list length changed", path)
		for i, v := range leg {
			expectNoDroppedKeys(fmt.Sprintf("%s[%d]", path, i), v, act[i], discarded)
		}
	}
}

// expectNoDroppedKey asserts that the value at k of leg, the legacy object at path,
// reaches act, the stored object.
func expectNoDroppedKey(
	path, k string,
	leg, act map[string]any,
	discarded set.Set[string],
) {
	GinkgoHelper()
	v, sk := leg[k], snakeKey(k)
	if av, ok := act[sk]; ok {
		expectNoDroppedKeys(path+"."+k, v, av, discarded)
		return
	}
	// The custom scale of a calibrated bridge joins the calibration in one curve.
	if variant, ok := leg["type"].(string); ok && sk == "custom_scale" &&
		strings.Contains(variant, "_bridge_") && act["scale"] != nil {
		return
	}
	if renamed, ok := legacyRenames[sk]; ok {
		if av, ok := act[renamed]; ok {
			expectNoDroppedKeys(path+"."+k, v, av, discarded)
			return
		}
	}
	if folded, ok := legacyCollapsed[sk]; ok {
		if _, ok := act[folded]; ok {
			return
		}
	}
	// A channel with no scaling has no scale.
	if scale, ok := v.(map[string]any); ok && scale["type"] == "none" {
		return
	}
	if discarded.Contains(sk) {
		return
	}
	if variant, ok := leg["type"].(string); ok &&
		legacyVariantDiscarded[variant].Contains(sk) {
		return
	}
	liftedInto, lifted := legacyLifted[sk]
	Expect(lifted).To(BeTrue(), "%s: dropped key %q", path, k)
	list, ok := act[liftedInto].([]any)
	Expect(ok).To(BeTrue(), "%s: %q lifted into no list", path, k)
	for i, el := range list {
		Expect(el).To(
			HaveKey(sk), "%s: %q missing from %s[%d]", path, k, liftedInto, i,
		)
	}
}

// findPair returns the element of list whose record key is key.
func findPair(list []any, key string) (map[string]any, bool) {
	for _, el := range list {
		m, ok := el.(map[string]any)
		if !ok {
			continue
		}
		for _, v := range m {
			if v == key {
				return m, true
			}
		}
	}
	return nil, false
}

// expectSubset asserts that every key path and leaf value in expected survives into
// actual. actual may carry extra keys (applied defaults, minted record keys).
func expectSubset(path string, expected, actual any) {
	GinkgoHelper()
	switch exp := expected.(type) {
	case map[string]any:
		act, ok := actual.(map[string]any)
		Expect(ok).To(BeTrue(), "%s: expected an object, got %T", path, actual)
		for k, v := range exp {
			// A null in a legacy file carried no value; the typed store may omit
			// the field entirely.
			if v == nil {
				continue
			}
			Expect(act).To(HaveKey(k), "%s: missing key %q", path, k)
			expectSubset(path+"."+k, v, act[k])
		}
	case []any:
		act, ok := actual.([]any)
		Expect(ok).To(BeTrue(), "%s: expected a list, got %T", path, actual)
		Expect(act).To(HaveLen(len(exp)), "%s: list length changed", path)
		for i, v := range exp {
			expectSubset(fmt.Sprintf("%s[%d]", path, i), v, act[i])
		}
	default:
		if expF, ok := asFloat(expected); ok {
			actF, ok := asFloat(actual)
			Expect(ok).To(BeTrue(), "%s: expected a number, got %T", path, actual)
			Expect(actF).To(Equal(expF), "%s: value changed", path)
			return
		}
		Expect(actual).To(Equal(expected), "%s: value changed", path)
	}
}

// channelFields name the fields of a stored config that hold channel keys.
var channelFields = set.New(
	"channel",
	"cmd_channel",
	"state_channel",
	"command_channel",
)

// isChannelField reports whether the stored or legacy field k holds a channel key.
func isChannelField(k string) bool {
	sk := snakeKey(k)
	if renamed, ok := legacyRenames[sk]; ok {
		sk = renamed
	}
	return channelFields.Contains(sk)
}

// rekey replaces each nonzero channel key that v holds with its value in keys.
func rekey(v any, keys map[float64]float64) {
	GinkgoHelper()
	switch v := v.(type) {
	case map[string]any:
		for k, f := range v {
			key, ok := asFloat(f)
			if !ok || !isChannelField(k) {
				rekey(f, keys)
				continue
			}
			if key != 0 {
				Expect(keys).To(HaveKey(key))
				v[k] = keys[key]
			}
		}
	case []any:
		for _, e := range v {
			rekey(e, keys)
		}
	}
}

// rekeyed returns the JSON in raw with each nonzero channel key replaced by its value
// in keys.
func rekeyed(raw []byte, keys map[float64]float64) []byte {
	GinkgoHelper()
	var v any
	Expect(json.Unmarshal(raw, &v)).To(Succeed())
	rekey(v, keys)
	return MustSucceed(json.Marshal(v))
}

// createFixtureTargets creates the channels, devices, and statuses that the fixtures in
// testdata reference, so an import keeps every key. The channel of the index field of a
// record is an index channel, and every other channel is virtual. It returns the key of
// the channel created for each channel key in the fixtures, and the device keys in the
// fixtures.
func createFixtureTargets(
	ctx context.Context,
	db *gorp.DB,
	channels *channel.Service,
	targets *tasktestutil.Targets,
) (map[float64]float64, set.Set[device.Key]) {
	GinkgoHelper()
	refs := fixtureReferences{
		channels: make(set.Set[float64]),
		indexes:  make(set.Set[float64]),
		devices:  make(set.Set[device.Key]),
		statuses: make(set.Set[status.Key]),
	}
	testdata := os.DirFS("testdata")
	glob := func(pattern string) []string {
		GinkgoHelper()
		return MustSucceed(fs.Glob(testdata, pattern))
	}
	paths := slices.Concat(
		glob("legacy/*.json"),
		glob("legacy/expected/*.json"),
		glob("released/*/*.json"),
	)
	for _, path := range paths {
		var stored any
		Expect(json.Unmarshal(MustSucceed(fs.ReadFile(testdata, path)), &stored)).
			To(Succeed())
		refs.add(stored)
	}
	fixtureKeys := slices.Sorted(maps.Keys(refs.channels))
	created := make([]channel.Channel, len(fixtureKeys))
	for i, key := range fixtureKeys {
		// A fixed name keeps a golden stable when the import copies the name.
		created[i] = channel.Channel{
			Name:     fmt.Sprintf("fixture_%d", int64(key)),
			DataType: telem.Float64T,
			Virtual:  true,
		}
		if refs.indexes.Contains(key) {
			created[i].DataType = telem.TimestampT
			created[i].Virtual = false
		}
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channels.NewWriter(tx).CreateMany(ctx, &created)
	})).To(Succeed())
	keys := make(map[float64]float64, len(fixtureKeys))
	for i, key := range channel.KeysFromChannels(created) {
		keys[fixtureKeys[i]] = float64(key)
	}
	for d := range refs.devices {
		Expect(targets.CreateDevice(ctx, d)).To(Succeed())
	}
	for st := range refs.statuses {
		Expect(targets.CreateStatus(ctx, st)).To(Succeed())
	}
	return keys, refs.devices
}

// fixtureReferences holds the keys that the fixtures reference.
type fixtureReferences struct {
	channels set.Set[float64]
	// indexes holds the channels of the index fields.
	indexes  set.Set[float64]
	devices  set.Set[device.Key]
	statuses set.Set[status.Key]
}

// add adds the references of v and of each value in it.
func (r fixtureReferences) add(v any) {
	switch v := v.(type) {
	case map[string]any:
		r.addIndex(v)
		for k, f := range v {
			switch key := f.(type) {
			case float64:
				if isChannelField(k) && key != 0 {
					r.channels.Add(key)
				}
			case string:
				if k == "device" && key != "" {
					r.devices.Add(key)
				}
				if k == "status" && key != "" {
					r.statuses.Add(key)
				}
			}
			r.add(f)
		}
	case []any:
		for _, e := range v {
			r.add(e)
		}
	}
}

// addIndex adds the channel of the index field of record, if it has one.
func (r fixtureReferences) addIndex(record map[string]any) {
	index, ok := record["index"].(string)
	fields, hasFields := record["fields"].([]any)
	if !ok || index == "" || !hasFields {
		return
	}
	for _, f := range fields {
		field, ok := f.(map[string]any)
		if !ok {
			continue
		}
		if ch, ok := field["channel"].(float64); ok && field["key"] == index {
			r.indexes.Add(ch)
		}
	}
}

// shared holds the keys of the shared items that a task file can bring.
type shared struct {
	icds         []icd.Key
	enumerations []enumeration.Key
	secrets      []secret.Key
	scales       []scale.Key
}

var _ = Describe("Legacy file import", Ordered, ContinueOnFailure, func() {
	var (
		db      *gorp.DB
		svc     *task.Service
		imexSvc *imex.Service
		configs config.Registry
		// toCreated maps each channel key in the fixtures to the key of the channel
		// created for it, and toFixture maps it back.
		toCreated, toFixture map[float64]float64
		secretSvc            *secret.Service
		icdSvc               *icd.Service
		enumerationSvc       *enumeration.Service
		scaleSvc             *scale.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		MustOpen(label.OpenService(ctx, label.ServiceConfig{
			DB: db,
		}))
		statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
			DB: db,
		}))
		roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{
			DB: db,
		}))
		rackSvc := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:                  db,
			HostKey:             1,
			Status:              statusSvc,
			HealthCheckInterval: 10 * telem.Millisecond,
			DriverRole: MustSucceed(
				racktestutil.CreateDriverRole(ctx, db, roleSvc),
			),
		}))
		deviceSvc := MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:     db,
			Status: statusSvc,
		}))
		secretSvc = secrettestutil.OpenService(ctx, db)
		certSvc := MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
			DB:      db,
			Secret:  secretSvc,
			Status:  statusSvc,
			Rack:    rackSvc.EmbeddedKey,
			HostKey: 1,
		}))
		MustOpen(arc.OpenTable(ctx, arc.TableConfig{DB: db, Status: statusSvc}))
		// The Arcs the Arc fixtures run.
		Expect(gorp.NewCreate[arc.Key, *arc.Arc]().Entries(&[]*arc.Arc{
			{Variant: arc.AutomationArc{Base: arc.Base{
				Key:    uuid.MustParse("3f5b0f65-40f5-4b2e-9c3a-8f4de1c07a42"),
				Name:   "arc",
				Source: arc.Source{Variant: arc.TextSource{}},
			}}},
			{Variant: arc.AutomationArc{Base: arc.Base{
				Key:    uuid.MustParse("9e2d61c8-7a13-4f0b-b5d9-1c6f2a84e357"),
				Name:   "arc_py",
				Source: arc.Source{Variant: arc.TextSource{}},
			}}},
		}).Exec(ctx, db)).To(Succeed())
		groupSvc := channeltestutil.OpenGroups(ctx, db)
		channelSvc := channeltestutil.OpenService(ctx, node, statusSvc, groupSvc)
		var devices set.Set[device.Key]
		toCreated, devices = createFixtureTargets(
			ctx,
			db,
			channelSvc,
			tasktestutil.NewTargets(tasktestutil.TargetsConfig{
				DB:     db,
				Device: deviceSvc,
				Status: statusSvc,
				Rack:   rackSvc.EmbeddedKey,
			}),
		)
		toFixture = make(map[float64]float64, len(toCreated))
		for fixture, created := range toCreated {
			toFixture[created] = fixture
		}
		enumerationSvc = MustOpen(enumeration.OpenService(
			ctx,
			enumeration.ServiceConfig{DB: db},
		))
		scaleSvc = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
		icdSvc = MustOpen(icd.OpenService(ctx, icd.ServiceConfig{
			DB:          db,
			ImEx:        imex.NewService(),
			Enumeration: enumerationSvc,
			Scale:       scaleSvc,
		}))
		niSvc := MustOpen(ni.OpenService(ctx, ni.ServiceConfig{
			DB:     db,
			Status: statusSvc,
			Scale:  scaleSvc,
		}))
		// The configs of each integration key a device by its typed key, so each
		// fixture below needs the records that the device cutover makes.
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := niSvc.Devices.NewWriter(tx)
			for d := range devices {
				dev := nidevice.Device{
					Key:          device.TypedKey(d),
					Rack:         rackSvc.EmbeddedKey,
					Name:         uuid.New().String(),
					ResourceName: d,
					Model:        "PXI-6255",
				}
				if err := w.Create(ctx, &dev); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		ethercatSvc := MustOpen(ethercat.OpenService(ctx, ethercat.ServiceConfig{
			DB:     db,
			Status: statusSvc,
			Scale:  scaleSvc,
		}))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			m := master.Master{
				Rack:      rackSvc.EmbeddedKey,
				Name:      "Bus",
				Interface: "eth0",
			}
			if err := ethercatSvc.Masters.NewWriter(tx).Create(ctx, &m); err != nil {
				return err
			}
			w := ethercatSvc.Slaves.NewWriter(tx)
			for d := range devices {
				s := slave.Slave{
					Key:    device.TypedKey(d),
					Rack:   rackSvc.EmbeddedKey,
					Name:   uuid.New().String(),
					Master: m.Key,
				}
				if err := w.Create(ctx, &s); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		opcuaSvc := MustOpen(opcua.OpenService(ctx, opcua.ServiceConfig{
			DB:          db,
			Status:      statusSvc,
			Secret:      secretSvc,
			Certificate: certSvc,
			Channel:     channelSvc,
			Scale:       scaleSvc,
		}))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := opcuaSvc.Servers.NewWriter(tx)
			for d := range devices {
				var conn server.Connection
				conn.SetDefaults()
				conn.Endpoint = "opc.tcp://localhost:4840"
				srv := server.Server{
					Key:        device.TypedKey(d),
					Rack:       rackSvc.EmbeddedKey,
					Name:       uuid.New().String(),
					Connection: conn,
				}
				if err := w.Create(ctx, &srv); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		modbusSvc := MustOpen(modbus.OpenService(ctx, modbus.ServiceConfig{
			DB:     db,
			Status: statusSvc,
			Scale:  scaleSvc,
		}))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := modbusSvc.Servers.NewWriter(tx)
			for d := range devices {
				srv := modbusserver.Server{
					Key:  device.TypedKey(d),
					Rack: rackSvc.EmbeddedKey,
					Name: uuid.New().String(),
					Connection: modbusserver.Connection{
						Variant: modbusserver.TCPConnection{
							Timeout: telem.Second,
							Address: net.Address{Host: "localhost"},
							UnitID:  1,
						},
					},
				}
				srv.RequestPolicy.SetDefaults()
				if err := w.Create(ctx, &srv); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		ljSvc := MustOpen(labjack.OpenService(ctx, labjack.ServiceConfig{
			DB:     db,
			Status: statusSvc,
			Scale:  scaleSvc,
		}))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := ljSvc.Devices.NewWriter(tx)
			serial := uint32(470010000)
			for d := range devices {
				serial++
				dev := ljdevice.Device{
					Key:        device.TypedKey(d),
					Rack:       rackSvc.EmbeddedKey,
					Name:       uuid.New().String(),
					Serial:     serial,
					Connection: ljdevice.ConnectionUSB,
					Model:      ljdevice.ModelT7,
				}
				if err := w.Create(ctx, &dev); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		kafkaSvc := MustOpen(kafka.OpenService(ctx, kafka.ServiceConfig{
			DB:          db,
			Channel:     channelSvc,
			ICD:         icdSvc,
			Enumeration: enumerationSvc,
			Status:      statusSvc,
			Secret:      secretSvc,
			Certificate: certSvc,
			Rack:        rackSvc,
		}))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			r := rack.Rack{
				Name:         "Kafka",
				Integrations: []rack.Integration{cluster.Integration},
			}
			if err := rackSvc.NewWriter(tx).Create(ctx, &r); err != nil {
				return err
			}
			w := kafkaSvc.Clusters.NewWriter(tx)
			for d := range devices {
				c := cluster.Cluster{
					Key:     device.TypedKey(d),
					Rack:    r.Key,
					Name:    uuid.New().String(),
					Brokers: []net.Address{{Host: "localhost"}},
				}
				c.SetDefaults()
				if err := w.Create(ctx, &c); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		httpSvc := MustOpen(http.OpenService(ctx, http.ServiceConfig{
			DB:          db,
			Channel:     channelSvc,
			ICD:         icdSvc,
			Enumeration: enumerationSvc,
			Status:      statusSvc,
			Secret:      secretSvc,
			Certificate: certSvc,
		}))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := httpSvc.Servers.NewWriter(tx)
			for d := range devices {
				srv := httpserver.Server{
					Key:     device.TypedKey(d),
					Rack:    rackSvc.EmbeddedKey,
					Name:    uuid.New().String(),
					Address: net.Address{Host: "localhost"},
				}
				srv.SetDefaults()
				if err := w.Create(ctx, &srv); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		stores := slices.Concat(
			MustOpen(arctask.OpenService(ctx, arctask.ServiceConfig{DB: db})).Stores(),
			ethercatSvc.Stores(),
			httpSvc.Stores(),
			kafkaSvc.Stores(),
			ljSvc.Stores(),
			modbusSvc.Stores(),
			niSvc.Stores(),
			opcuaSvc.Stores(),
			MustOpen(pagerduty.OpenService(ctx, pagerduty.ServiceConfig{
				DB:     db,
				Secret: secretSvc,
				Rack:   secrettestutil.CoreRack,
			})).Stores(),
			MustOpen(racktask.OpenService(ctx, racktask.ServiceConfig{
				DB: db,
			})).Stores(),
		)
		configs = MustSucceed(config.NewRegistry(stores...))
		imexSvc = imex.NewService()
		svc = MustOpen(task.OpenService(ctx, task.ServiceConfig{
			DB:      db,
			Rack:    rackSvc,
			Status:  statusSvc,
			ImEx:    imexSvc,
			Configs: configs,
		}))
	})

	// Scan and rack status tasks are created internal by the driver on rack boot;
	// internal tasks got no ontology resource in released cores, so no released
	// Console surface could export them and they carry no legacy fixture.
	neverExported := func(t string) bool {
		return strings.HasSuffix(t, "_scan") ||
			t == "ni_scanner" ||
			t == "rack_status"
	}

	It("covers every registered config type with a fixture", func() {
		entries := MustSucceed(os.ReadDir(filepath.Join("testdata", "legacy")))
		fixtures := make(set.Set[string], len(entries))
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			fixtures.Add(strings.TrimSuffix(e.Name(), ".json"))
		}
		for _, t := range configs.Types() {
			if neverExported(t) {
				continue
			}
			Expect(fixtures.Contains(t)).To(
				BeTrue(), "registered config type %q has no legacy fixture", t,
			)
		}
		for f := range fixtures {
			owned := false
			for _, t := range configs.Types() {
				if strings.HasPrefix(f, t) {
					owned = true
					break
				}
			}
			Expect(owned).To(
				BeTrue(), "fixture %q matches no registered config type", f,
			)
		}
	})

	// sharedKeys returns the keys of the stored ICDs, enumerations, secrets, and
	// scales.
	sharedKeys := func(ctx context.Context) shared {
		GinkgoHelper()
		var (
			icds         []icd.ICD
			enumerations []enumeration.Enumeration
			secrets      []secret.Secret
			scales       []scale.Scale
		)
		Expect(icdSvc.NewRetrieve().Entries(&icds).Exec(ctx, db)).To(Succeed())
		Expect(enumerationSvc.NewRetrieve().Entries(&enumerations).Exec(ctx, db)).
			To(Succeed())
		Expect(secretSvc.NewRetrieve().Entries(&secrets).Exec(ctx, db)).To(Succeed())
		Expect(scaleSvc.NewRetrieve().Entries(&scales).Exec(ctx, db)).To(Succeed())
		return shared{
			icds: lo.Map(icds, func(i icd.ICD, _ int) icd.Key { return i.Key }),
			enumerations: lo.Map(
				enumerations,
				func(e enumeration.Enumeration, _ int) enumeration.Key { return e.Key },
			),
			secrets: lo.Map(
				secrets,
				func(s secret.Secret, _ int) secret.Key { return s.Base().Key },
			),
			scales: lo.Map(
				scales,
				func(s scale.Scale, _ int) scale.Key { return s.Key },
			),
		}
	}

	// Each fixture in testdata/legacy is a frozen copy of what a released Console
	// exported for its task type, with every schema field set to a distinctive
	// non-default value. A type with more than one released shape carries one fixture
	// per shape, suffixed with the shape's distinguishing trait. Importing a fixture
	// must land every field in the typed config store. Two checks cover that: every
	// fixture key reaches the stored record, catching one the rewrite drops, and the
	// rewrite's output is a subset of the stored record, catching a key the new
	// schema does not accept, a mis-renamed key, or a corrupted value.
	// importFile imports raw as a task file named name and returns its envelope and the
	// stored task.
	importFile := func(ctx context.Context, raw []byte, name string) (
		imex.Envelope,
		task.Task,
	) {
		GinkgoHelper()
		had := sharedKeys(ctx)
		var env imex.Envelope
		Expect(json.Unmarshal(raw, &env)).To(Succeed())
		var id resource.ID
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			id, err = imexSvc.Import(ctx, tx, env, imex.ImportOptions{
				Filename: name + ".json",
			})
			return err
		})).To(Succeed())
		key := uuid.MustParse(id.Key)
		// Files of several releases hold one name, and the import names the shared
		// items that it makes after the task.
		DeferCleanup(func(ctx SpecContext) {
			made := sharedKeys(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.NewWriter(tx).Delete(ctx, key, false); err != nil {
					return err
				}
				if err := icdSvc.NewWriter(tx).
					Delete(ctx, lo.Without(made.icds, had.icds...)...); err != nil {
					return err
				}
				if err := enumerationSvc.NewWriter(tx).Delete(
					ctx, lo.Without(made.enumerations, had.enumerations...)...,
				); err != nil {
					return err
				}
				if err := scaleSvc.NewWriter(tx).
					Delete(ctx, lo.Without(made.scales, had.scales...)...); err != nil {
					return err
				}
				return secretSvc.NewWriter(tx).
					Delete(ctx, lo.Without(made.secrets, had.secrets...)...)
			})).To(Succeed())
		})
		var imported task.Task
		Expect(svc.NewRetrieve().
			Where(task.MatchKeys(key)).
			Entry(&imported).
			Exec(ctx, db)).To(Succeed())
		return env, imported
	}

	// revealICD returns ep with the key of its ICD, and the message and field keys of
	// its write, its request, and each read, swapped for their names in the ICD that
	// the import made. A message that sends an HTTP request also shows that request,
	// and a request of a read shows its payload, with each key swapped for its name. So
	// the golden freezes the method, path, parameters, and body that the import moved
	// into the ICD.
	revealICD := func(ctx context.Context, ep map[string]any) map[string]any {
		GinkgoHelper()
		var ic icd.ICD
		Expect(icdSvc.NewRetrieve().
			Where(icd.MatchKeys(uuid.MustParse(as[string](ep["icd"])))).
			Entry(&ic).
			Exec(ctx, db)).To(Succeed())
		var messages []any
		Expect(json.Unmarshal(MustSucceed(json.Marshal(ic.Messages)), &messages)).
			To(Succeed())
		// Each message, field, and HTTP parameter is an object with a key and a name.
		names := make(map[string]string)
		var collect func(v any)
		collect = func(v any) {
			switch v := v.(type) {
			case map[string]any:
				key, hasKey := v["key"].(string)
				n, hasName := v["name"].(string)
				if hasKey && hasName {
					names[key] = n
				}
				for _, e := range v {
					collect(e)
				}
			case []any:
				for _, e := range v {
					collect(e)
				}
			}
		}
		collect(messages)
		var swap func(v any) any
		swap = func(v any) any {
			switch v := v.(type) {
			case string:
				if n, ok := names[v]; ok {
					return n
				}
			case map[string]any:
				swapped := make(map[string]any, len(v))
				for k, e := range v {
					swapped[k] = swap(e)
				}
				return swapped
			case []any:
				swapped := make([]any, len(v))
				for i, e := range v {
					swapped[i] = swap(e)
				}
				return swapped
			}
			return v
		}
		name := func(key any) string {
			GinkgoHelper()
			n, ok := names[as[string](key)]
			Expect(ok).To(BeTrue(), "key %v is not in ICD %s", key, ic.Name)
			return n
		}
		find := func(key any) map[string]any {
			GinkgoHelper()
			at := slices.IndexFunc(messages, func(m any) bool {
				return as[map[string]any](m)["key"] == key
			})
			Expect(at).ToNot(Equal(-1), "message %v is not in ICD %s", key, ic.Name)
			return as[map[string]any](messages[at])
		}
		revealMessage := func(m any) map[string]any {
			GinkgoHelper()
			revealed := maps.Clone(as[map[string]any](m))
			if request := find(revealed["message"])["http"]; request != nil {
				revealed["http"] = swap(request)
			}
			revealed["message"] = name(revealed["message"])
			if t, ok := revealed["time"]; ok {
				revealed["time"] = name(t)
			}
			for _, list := range []string{"bindings", "disabled_bindings"} {
				bindings := as[[]any](revealed[list])
				revealedBindings := make([]any, len(bindings))
				for j, b := range bindings {
					binding := maps.Clone(as[map[string]any](b))
					binding["field"] = name(binding["field"])
					revealedBindings[j] = binding
				}
				revealed[list] = revealedBindings
			}
			return revealed
		}
		revealed := maps.Clone(ep)
		revealed["icd"] = ic.Name
		if write, ok := ep["message"]; ok {
			revealed["message"] = revealMessage(write)
			return revealed
		}
		if request, ok := ep["request"]; ok {
			revealedRequest := revealMessage(request)
			key := as[map[string]any](request)["message"]
			revealedRequest["payload"] = swap(find(key)["payload"])
			revealed["request"] = revealedRequest
		}
		reads := as[[]any](ep["messages"])
		revealedReads := make([]any, len(reads))
		for i, r := range reads {
			revealedReads[i] = revealMessage(r)
		}
		revealed["messages"] = revealedReads
		return revealed
	}

	// revealICDs returns v with each entry of the lists at path revealed by revealICD.
	var revealICDs func(context.Context, map[string]any, []string) map[string]any
	revealICDs = func(
		ctx context.Context,
		v map[string]any,
		path []string,
	) map[string]any {
		GinkgoHelper()
		if len(path) == 0 {
			return revealICD(ctx, v)
		}
		entries := as[[]any](v[path[0]])
		revealed := make([]any, len(entries))
		for i, e := range entries {
			revealed[i] = revealICDs(ctx, as[map[string]any](e), path[1:])
		}
		v = maps.Clone(v)
		v[path[0]] = revealed
		return v
	}

	// revealScales returns config with the key of the scale of each channel swapped for
	// the curve and the units of the scale that the import made.
	revealScales := func(ctx context.Context, config map[string]any) map[string]any {
		GinkgoHelper()
		channels, ok := config["channels"].([]any)
		if !ok {
			return config
		}
		revealed := make([]any, len(channels))
		for i, c := range channels {
			ch := maps.Clone(as[map[string]any](c))
			if key, ok := ch["scale"].(string); ok {
				var (
					s scale.Scale
					c map[string]any
				)
				Expect(scaleSvc.NewRetrieve().
					Where(scale.MatchKeys(uuid.MustParse(key))).
					Entry(&s).
					Exec(ctx, db)).To(Succeed())
				Expect(json.Unmarshal(MustSucceed(json.Marshal(s.Curve)), &c)).
					To(Succeed())
				c["raw_unit"], c["scaled_unit"] = s.RawUnit, s.ScaledUnit
				ch["scale"] = c
			}
			revealed[i] = ch
		}
		config = maps.Clone(config)
		config["channels"] = revealed
		return config
	}

	// reveal returns the config of imported with the key of each secret it holds
	// swapped for the value the import read, and each key of an ICD that the import
	// made swapped for its name, and that of each scale for its curve. The import keys
	// the topic of a Kafka read at random, so that key becomes the topic name.
	reveal := func(ctx context.Context, imported task.Task) map[string]any {
		GinkgoHelper()
		config := maps.Clone(revealScales(ctx, imported.Config))
		if l, ok := legacyICDs[imported.Type]; ok {
			config = revealICDs(ctx, config, l.holders)
		}
		if imported.Type == "kafka_read" {
			topics := as[[]any](config["topics"])
			revealed := make([]any, len(topics))
			for i, t := range topics {
				topic := maps.Clone(as[map[string]any](t))
				topic["key"] = topic["name"]
				revealed[i] = topic
			}
			config["topics"] = revealed
		}
		fields, ok := legacySecrets[imported.Type]
		if !ok {
			return config
		}
		rawKey, ok := config[fields.key].(string)
		Expect(ok).To(BeTrue())
		key := uuid.MustParse(rawKey)
		values := MustSucceed(secretSvc.Reveal(ctx, db, key))
		delete(config, fields.key)
		config[fields.plain] = string(values[key])
		return config
	}

	DescribeTable("preserves every field of a released Console export",
		func(ctx SpecContext, fixture string) {
			raw := rekeyed(MustSucceed(fs.ReadFile(
				os.DirFS("testdata"), "legacy/"+fixture+".json",
			)), toCreated)
			env, imported := importFile(ctx, raw, fixture)
			Expect(strings.HasPrefix(fixture, env.Type)).To(
				BeTrue(), "fixture %q must be named for its type %q", fixture, env.Type,
			)
			Expect(imported.Type).To(Equal(env.Type))
			Expect(imported.Name).To(Equal(fixture))

			var fixtureBody map[string]any
			Expect(json.Unmarshal(raw, &fixtureBody)).To(Succeed())
			deleteEnvelope(fixtureBody)
			expectNoDroppedKeys(
				"config",
				fixtureBody,
				revealScales(ctx, imported.Config),
				legacyDiscarded[env.Type],
			)

			var legacy map[string]any
			Expect(json.Unmarshal(raw, &legacy)).To(Succeed())
			deleteEnvelope(legacy)
			store := MustBeOK(configs.Store(env.Type))
			expected := MustSucceed(
				MustSucceed(store.Decode(ctx, 0, legacy)).Normalize(ctx, db),
			)
			// The store assigns the key on write, and the import moves what a config
			// staged into shared items.
			delete(expected, "key")
			delete(expected, "inline")
			l, icds := legacyICDs[env.Type]
			if icds {
				l.rebuilt(expected)
			}
			revealed := reveal(ctx, imported)
			expectSubset("config", map[string]any(expected), revealed)

			// The rewrite and the ladder must leave their own output unchanged. An
			// unversioned copy of a config reads each secret key as a plain value,
			// reads each typed device key as a legacy key, and stages again the fields
			// that the import moved into an ICD.
			reimportErr, unreadable := legacyReimportErrors[fixture]
			if unreadable {
				Expect(store.Decode(ctx, 0, imported.Config)).Error().
					To(MatchError(ContainSubstring(reimportErr)))
			}
			_, moved := legacySecrets[env.Type]
			if unreadable || moved || icds || legacyRekeyed.Contains(env.Type) {
				Expect(
					MustSucceed(
						store.Decode(ctx, store.Format().Version, imported.Config),
					).Normalize(ctx, db),
				).
					To(Equal(imported.Config))
			} else {
				Expect(
					MustSucceed(
						store.Decode(ctx, 0, imported.Config),
					).Normalize(ctx, db),
				).
					To(Equal(imported.Config))
			}

			// The golden file freezes the canonical stored record independently of
			// the rewrite under test: a rewrite edit that silently drops a released
			// field passes the subset check above (the expected side loses the field
			// too) but diffs here. Regenerate deliberately with
			// UPDATE_LEGACY_GOLDENS=1 after reviewing the diff.
			canonical := make(map[string]any, len(revealed))
			for k, v := range revealed {
				if k != "key" {
					canonical[k] = v
				}
			}
			rekey(canonical, toFixture)
			golden := "legacy/expected/" + fixture + ".json"
			// The trailing newline keeps regenerated goldens Prettier-clean.
			goldenBytes := append(
				MustSucceed(
					json.Marshal(
						canonical,
						jsontext.WithIndent("  "),
						json.Deterministic(true),
					),
				),
				'\n',
			)
			if os.Getenv("UPDATE_LEGACY_GOLDENS") != "" {
				Expect(
					os.WriteFile(filepath.Join("testdata", golden), goldenBytes, 0o644),
				).
					To(Succeed())
			} else {
				want := MustSucceed(fs.ReadFile(os.DirFS("testdata"), golden))
				Expect(string(goldenBytes)).To(MatchJSON(want))
			}
		},
		Entry(nil, "arc"),
		Entry(nil, "arc_py"),
		Entry(nil, "ethercat_read"),
		Entry(nil, "ethercat_write"),
		Entry(nil, "http_read"),
		Entry(nil, "http_read_list"),
		Entry(nil, "http_write"),
		Entry(nil, "kafka_read"),
		Entry(nil, "kafka_write"),
		Entry(nil, "labjack_read"),
		Entry(nil, "labjack_read_py_no_scale"),
		Entry(nil, "labjack_write"),
		Entry(nil, "labjack_write_cmd_key"),
		Entry(nil, "modbus_read"),
		Entry(nil, "modbus_write"),
		Entry(nil, "ni_analog_read"),
		Entry(nil, "ni_analog_read_config_device"),
		Entry(nil, "ni_analog_read_py"),
		Entry(nil, "ni_analog_write"),
		Entry(nil, "ni_counter_read"),
		Entry(nil, "ni_counter_read_py"),
		Entry(nil, "ni_counter_read_py_ext_controlled"),
		Entry(nil, "ni_counter_read_py_velocity"),
		Entry(nil, "ni_digital_read"),
		Entry(nil, "ni_digital_write"),
		Entry(nil, "opc_read"),
		Entry(nil, "opc_read_array"),
		Entry(nil, "opc_write"),
		Entry(nil, "pagerduty_alert"),
	)

	// Each file in testdata/released/<release> is what that stable Core exported after
	// importing the Console fixture of the same name. Importing it must store the same
	// record as importing the fixture, which the fixture's golden freezes.
	DescribeTable("stores a released Core export as its Console fixture",
		func(ctx SpecContext, release, fixture string) {
			testdata := os.DirFS("testdata")
			raw := rekeyed(MustSucceed(fs.ReadFile(
				testdata, "released/"+release+"/"+fixture+".json",
			)), toCreated)
			_, imported := importFile(ctx, raw, fixture)
			config := reveal(ctx, imported)
			delete(config, "key")
			rekey(config, toFixture)
			golden := MustSucceed(fs.ReadFile(
				testdata, "legacy/expected/"+fixture+".json",
			))
			Expect(MustSucceed(json.Marshal(config))).To(MatchJSON(golden))
		},
		Entry(nil, "v0.58.2", "http_read"),
		Entry(nil, "v0.58.2", "http_read_list"),
		Entry(nil, "v0.58.2", "http_write"),
		Entry(nil, "v0.59.0", "http_read"),
		Entry(nil, "v0.59.0", "http_read_list"),
		Entry(nil, "v0.59.2", "ethercat_read"),
		Entry(nil, "v0.59.2", "ethercat_write"),
		Entry(nil, "v0.59.2", "http_read"),
		Entry(nil, "v0.59.2", "http_read_list"),
		Entry(nil, "v0.59.2", "http_write"),
		Entry(nil, "v0.59.2", "labjack_read"),
		Entry(nil, "v0.59.2", "labjack_read_py_no_scale"),
		Entry(nil, "v0.59.2", "labjack_write"),
		Entry(nil, "v0.59.2", "labjack_write_cmd_key"),
		Entry(nil, "v0.59.2", "modbus_read"),
		Entry(nil, "v0.59.2", "modbus_write"),
		Entry(nil, "v0.59.2", "ni_analog_read"),
		Entry(nil, "v0.59.2", "ni_analog_read_config_device"),
		Entry(nil, "v0.59.2", "ni_analog_read_py"),
		Entry(nil, "v0.59.2", "ni_analog_write"),
		Entry(nil, "v0.59.2", "ni_counter_read"),
		Entry(nil, "v0.59.2", "ni_counter_read_py"),
		Entry(nil, "v0.59.2", "ni_counter_read_py_ext_controlled"),
		Entry(nil, "v0.59.2", "ni_counter_read_py_velocity"),
		Entry(nil, "v0.59.2", "ni_digital_read"),
		Entry(nil, "v0.59.2", "ni_digital_write"),
		Entry(nil, "v0.59.2", "opc_read"),
		Entry(nil, "v0.59.2", "opc_read_array"),
		Entry(nil, "v0.59.2", "opc_write"),
		Entry(nil, "v0.59.2", "pagerduty_alert"),
		Entry(nil, "v0.62.0", "http_read"),
		Entry(nil, "v0.62.0", "http_read_list"),
	)

	// A 0.62 Core exported the fields of each HTTP read endpoint inline. The import
	// must move each one into the message of the endpoint's ICD under its name, and
	// bind the channel of each enabled field.
	DescribeTable("moves the fields of a released 0.62 HTTP read endpoint into an ICD",
		func(ctx SpecContext, fixture string) {
			type binding struct {
				field   string
				channel float64
			}
			raw := rekeyed(MustSucceed(fs.ReadFile(
				os.DirFS("testdata"), "released/v0.62.0/"+fixture+".json",
			)), toCreated)
			var exported map[string]any
			Expect(json.Unmarshal(raw, &exported)).To(Succeed())
			_, imported := importFile(ctx, raw, fixture)
			endpoints := as[[]any](imported.Config["endpoints"])
			for i, ep := range as[[]any](exported["endpoints"]) {
				exportedFields := as[[]any](as[map[string]any](ep)["fields"])
				names := make([]string, 0, len(exportedFields))
				bound := make([]binding, 0, len(exportedFields))
				for _, f := range exportedFields {
					field := as[map[string]any](f)
					names = append(names, as[string](field["name"]))
					if !as[bool](field["disabled"]) {
						bound = append(bound, binding{
							field:   as[string](field["name"]),
							channel: as[float64](field["channel"]),
						})
					}
				}
				stored := as[map[string]any](endpoints[i])
				var ic icd.ICD
				Expect(icdSvc.NewRetrieve().
					Where(icd.MatchKeys(uuid.MustParse(as[string](stored["icd"])))).
					Entry(&ic).
					Exec(ctx, db)).To(Succeed())
				reads := as[[]any](stored["messages"])
				Expect(reads).To(HaveLen(1))
				read := as[map[string]any](reads[0])
				at := slices.IndexFunc(ic.Messages, func(m icd.Message) bool {
					return m.Key.String() == read["message"]
				})
				Expect(at).ToNot(Equal(-1))
				fields := as[icd.JSONPayload](ic.Messages[at].Payload.Variant).Fields
				fieldNames := make([]string, 0, len(fields))
				nameOf := make(map[string]string, len(fields))
				for _, f := range fields {
					fieldNames = append(fieldNames, f.Base().Name)
					nameOf[f.Base().Key.String()] = f.Base().Name
				}
				Expect(fieldNames).To(Equal(names))
				bindings := as[[]any](read["bindings"])
				got := make([]binding, 0, len(bindings))
				for _, b := range bindings {
					entry := as[map[string]any](b)
					got = append(got, binding{
						field:   nameOf[as[string](entry["field"])],
						channel: as[float64](entry["channel"]),
					})
				}
				Expect(got).To(Equal(bound))
			}
		},
		Entry(nil, "http_read"),
		Entry(nil, "http_read_list"),
	)

	It("gives the enum values of a released 0.62 HTTP read field states",
		func(ctx SpecContext) {
			raw := rekeyed(MustSucceed(fs.ReadFile(
				os.DirFS("testdata"), "released/v0.62.0/http_read.json",
			)), toCreated)
			_, imported := importFile(ctx, raw, "http_read")
			stored := as[map[string]any](as[[]any](imported.Config["endpoints"])[0])
			var ic icd.ICD
			Expect(icdSvc.NewRetrieve().
				Where(icd.MatchKeys(uuid.MustParse(as[string](stored["icd"])))).
				Entry(&ic).
				Exec(ctx, db)).To(Succeed())
			var mode icd.JSONField
			for _, m := range ic.Messages {
				// A request message sends the request, which can be text, and the
				// replies are JSON.
				if m.HTTP != nil {
					continue
				}
				for _, f := range as[icd.JSONPayload](m.Payload.Variant).Fields {
					if f.Base().Name == "fixture_http_mode" {
						mode = f
					}
				}
			}
			// The fixture channels are float64, so the field lifts as a float.
			Expect(mode.Variant).To(BeAssignableToTypeOf(icd.FloatJSONField{}))
			icdtestutil.ExpectStates(
				ctx,
				db,
				enumerationSvc,
				mode,
				ic.Name+": fixture_http_mode",
				enumeration.Entry{Value: 3, Name: "faulted"},
				enumeration.Entry{Value: 1, Name: "idle"},
				enumeration.Entry{Value: 2, Name: "running"},
			)
		},
	)
})

// deleteEnvelope removes from file the keys that the import reads into the task, not
// into its config.
func deleteEnvelope(file map[string]any) {
	for _, k := range []string{"name", "type", "version"} {
		delete(file, k)
	}
}

// as returns v as a T, and fails the spec when v is not a T.
func as[T any](v any) T {
	GinkgoHelper()
	t, ok := v.(T)
	Expect(ok).To(BeTrue())
	return t
}
