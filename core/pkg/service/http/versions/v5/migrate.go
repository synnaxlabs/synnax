// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v5 holds version 5 of the HTTP task config format, the current one. Its
// migrations lift v4 configs, stage their inline requests and fields for ICDs, and
// repair stored rates.
package v5

import (
	"context"
	"encoding/json/v2"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	v4 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v4"
	"github.com/synnaxlabs/x/errors"
	http "github.com/synnaxlabs/x/http/versions/v0"
	"go.uber.org/zap"
)

// MigrateReadConfig lifts a v4 read config to v5, with the request and the fields of
// each endpoint staged in Inline.
func MigrateReadConfig(ctx context.Context, old v4.ReadConfig) (ReadConfig, error) {
	cfg, err := autoMigrateReadConfig(ctx, old)
	if err != nil || len(old.Endpoints) == 0 {
		return cfg, err
	}
	staged := make([]InlineEndpoint, len(old.Endpoints))
	for i, ep := range old.Endpoints {
		staged[i] = InlineEndpoint{
			Key:         ep.Key,
			Index:       ep.Index,
			Fields:      ep.Fields,
			Method:      http.Method(ep.Method),
			Path:        string(ep.Path),
			Headers:     headersOf(ep.Headers),
			QueryParams: queryParamsOf(ep.QueryParams),
			Body:        ep.Body,
		}
	}
	cfg.Inline = &InlineRead{Endpoints: staged}
	return cfg, nil
}

// MigrateReadEndpoint lifts a v4 read endpoint to v5, with no ICD, request, or
// messages. MigrateReadConfig stages its request and fields.
func MigrateReadEndpoint(
	ctx context.Context,
	old v4.ReadEndpoint,
) (ReadEndpoint, error) {
	return autoMigrateReadEndpoint(ctx, old)
}

// MigrateWriteConfig lifts a v4 write config to v5, with the key, request, channel, and
// fields of each endpoint staged in Inline.
func MigrateWriteConfig(ctx context.Context, old v4.WriteConfig) (WriteConfig, error) {
	cfg, err := autoMigrateWriteConfig(ctx, old)
	if err != nil || len(old.Endpoints) == 0 {
		return cfg, err
	}
	staged := make([]InlineWriteEndpoint, len(old.Endpoints))
	for i, ep := range old.Endpoints {
		staged[i] = InlineWriteEndpoint{
			Key:         ep.Key,
			Channel:     ep.Channel,
			Fields:      ep.Fields,
			Method:      http.Method(ep.Method),
			Path:        string(ep.Path),
			Headers:     headersOf(ep.Headers),
			QueryParams: queryParamsOf(ep.QueryParams),
		}
	}
	cfg.Inline = &InlineWrite{Endpoints: staged}
	return cfg, nil
}

// MigrateWriteEndpoint lifts a v4 write endpoint to v5, with no ICD and no message.
// MigrateWriteConfig stages its request and body.
func MigrateWriteEndpoint(
	ctx context.Context,
	old v4.WriteEndpoint,
) (WriteEndpoint, error) {
	return autoMigrateWriteEndpoint(ctx, old)
}

func headersOf(hs []v4.Header) []http.Header {
	return lo.Map(hs, func(h v4.Header, _ int) http.Header {
		return http.Header{Name: h.Name, Value: h.Value}
	})
}

func queryParamsOf(qs []v4.QueryParam) []http.QueryParam {
	return lo.Map(qs, func(q v4.QueryParam, _ int) http.QueryParam {
		return http.QueryParam{Parameter: q.Parameter, Value: q.Value}
	})
}

// NoteLift returns the note for ResolveReadConfig that logs each change to a field of
// the config with key through ins.
func NoteLift(ins alamos.Instrumentation, key uuid.UUID) func(path, change string) {
	return noteLift(ins, "changed an HTTP read field to v5", key)
}

// NoteWriteLift returns the note for ResolveWriteConfig that logs each change to a
// field of the config with key through ins.
func NoteWriteLift(
	ins alamos.Instrumentation,
	key uuid.UUID,
) func(path, change string) {
	return noteLift(ins, "changed an HTTP write field to v5", key)
}

func noteLift(
	ins alamos.Instrumentation,
	message string,
	key uuid.UUID,
) func(path, change string) {
	return func(path, change string) {
		ins.L.Warn(
			message,
			zap.Stringer("config", key),
			zap.String("field", path),
			zap.String("change", change),
		)
	}
}

// QuarantinedReadEndpointsKVPrefix is the KV key prefix under which ReadMigration
// stages the read endpoints that use TRACE or CONNECT, which v5 removes. The rest of
// the key is the config key as a string, and the value is the v4 endpoints as JSON.
const QuarantinedReadEndpointsKVPrefix = "sy_http_read_quarantined_endpoints/"

// QuarantinedReadEndpointsKVKey returns the KV key of the quarantined read endpoints of
// the config with the given key.
func QuarantinedReadEndpointsKVKey(key uuid.UUID) []byte {
	return []byte(QuarantinedReadEndpointsKVPrefix + key.String())
}

// QuarantinedWriteEndpointsKVPrefix is QuarantinedReadEndpointsKVPrefix for write
// endpoints, staged by WriteMigration.
const QuarantinedWriteEndpointsKVPrefix = "sy_http_write_quarantined_endpoints/"

// QuarantinedWriteEndpointsKVKey returns the KV key of the quarantined write endpoints
// of the config with the given key.
func QuarantinedWriteEndpointsKVKey(key uuid.UUID) []byte {
	return []byte(QuarantinedWriteEndpointsKVPrefix + key.String())
}

func removedMethod(m v4.Method) bool {
	return m == v4.MethodTrace || m == v4.MethodConnect
}

// quarantine stages the endpoints of the config with key config that use a removed
// method under kvKey, logs a warning for each one, and returns the other endpoints.
func quarantine[E any](
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	kvKey []byte,
	config uuid.UUID,
	endpoints []E,
	describe func(E) (key string, method v4.Method),
) ([]E, error) {
	kept, removed := lo.FilterReject(endpoints, func(ep E, _ int) bool {
		_, m := describe(ep)
		return !removedMethod(m)
	})
	if len(removed) == 0 {
		return endpoints, nil
	}
	b, err := json.Marshal(removed)
	if err != nil {
		return nil, errors.Wrapf(err, "config %s", config)
	}
	if err = tx.Set(ctx, kvKey, b); err != nil {
		return nil, err
	}
	for _, ep := range removed {
		key, m := describe(ep)
		ins.L.Warn(
			"quarantined an HTTP endpoint that uses a removed method",
			zap.Stringer("config", config),
			zap.String("endpoint", key),
			zap.String("method", string(m)),
		)
	}
	return kept, nil
}

// StagedFieldsKVPrefix is the KV key prefix under which ReadMigration stages the fields
// of each config. The rest of the key is the config key as a string, and the value is
// the InlineRead that holds the fields, as JSON.
const StagedFieldsKVPrefix = "sy_http_read_staged_fields/"

// StagedFieldsKVKey returns the staging KV key of the fields of the config with the
// given key.
func StagedFieldsKVKey(key uuid.UUID) []byte {
	return []byte(StagedFieldsKVPrefix + key.String())
}

// ReadMigration lifts each stored v4 read config to v5. The v5 shape does not store
// Inline, so ReadMigration stages it under StagedFieldsKVPrefix. It moves each endpoint
// that uses TRACE or CONNECT to QuarantinedReadEndpointsKVPrefix and logs a warning.
var ReadMigration = migrate.New(
	"v63_http_read_stage",
	func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
		var olds []v4.ReadConfig
		if err := gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *v4.ReadConfig](), &olds).
			Exec(ctx, tx); err != nil || len(olds) == 0 {
			return err
		}
		news := make([]ReadConfig, len(olds))
		for i, old := range olds {
			var err error
			if old.Endpoints, err = quarantine(
				ctx,
				tx,
				ins,
				QuarantinedReadEndpointsKVKey(old.Key),
				old.Key,
				old.Endpoints,
				func(ep v4.ReadEndpoint) (string, v4.Method) { return ep.Key, ep.Method },
			); err != nil {
				return err
			}
			cfg, err := MigrateReadConfig(ctx, old)
			if err != nil {
				return errors.Wrapf(err, "config %s", old.Key)
			}
			if cfg.Inline != nil {
				b, err := json.Marshal(cfg.Inline)
				if err != nil {
					return errors.Wrapf(err, "config %s", old.Key)
				}
				if err = tx.Set(ctx, StagedFieldsKVKey(cfg.Key), b); err != nil {
					return err
				}
				cfg.Inline = nil
			}
			news[i] = cfg
		}
		return gorp.WrapWriter[uuid.UUID, *ReadConfig](
			tx,
		).Set(ctx, lo.ToSlicePtr(news)...)
	},
)

// StagedWriteFieldsKVPrefix is the KV key prefix under which WriteMigration stages the
// channel and fields of each config. The rest of the key is the config key as a string,
// and the value is the InlineWrite that holds them, as JSON.
const StagedWriteFieldsKVPrefix = "sy_http_write_staged_fields/"

// StagedWriteFieldsKVKey returns the staging KV key of the channel and fields of the
// config with the given key.
func StagedWriteFieldsKVKey(key uuid.UUID) []byte {
	return []byte(StagedWriteFieldsKVPrefix + key.String())
}

// WriteMigration lifts each stored v4 write config to v5. The v5 shape does not store
// Inline, so WriteMigration stages it under StagedWriteFieldsKVPrefix. It moves each
// endpoint that uses TRACE or CONNECT to QuarantinedWriteEndpointsKVPrefix and logs a
// warning.
var WriteMigration = migrate.New(
	"v63_http_write_stage",
	func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
		var olds []v4.WriteConfig
		if err := gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *v4.WriteConfig](), &olds).
			Exec(ctx, tx); err != nil ||
			len(olds) == 0 {
			return err
		}
		news := make([]WriteConfig, len(olds))
		for i, old := range olds {
			var err error
			if old.Endpoints, err = quarantine(
				ctx,
				tx,
				ins,
				QuarantinedWriteEndpointsKVKey(old.Key),
				old.Key,
				old.Endpoints,
				func(ep v4.WriteEndpoint) (string, v4.Method) { return ep.Key, ep.Method },
			); err != nil {
				return err
			}
			cfg, err := MigrateWriteConfig(ctx, old)
			if err != nil {
				return errors.Wrapf(err, "config %s", old.Key)
			}
			if cfg.Inline != nil {
				b, err := json.Marshal(cfg.Inline)
				if err != nil {
					return errors.Wrapf(err, "config %s", old.Key)
				}
				if err = tx.Set(ctx, StagedWriteFieldsKVKey(cfg.Key), b); err != nil {
					return err
				}
				cfg.Inline = nil
			}
			news[i] = cfg
		}
		return gorp.WrapWriter[uuid.UUID, *WriteConfig](
			tx,
		).Set(ctx, lo.ToSlicePtr(news)...)
	},
)
