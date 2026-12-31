// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package resource identifies each Core record by type and key. Its Service searches
// and retrieves records of every type.
package resource

import (
	"context"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// ParseID parses the given key into an ID.
func ParseID(key string) (ID, error) {
	// The key keeps any later colons: "foo:bar:baz" parses as
	// ID{Type: "foo", Key: "bar:baz"}.
	split := strings.SplitN(key, ":", 2)
	if len(split) != 2 {
		return ID{}, errors.Wrapf(
			validate.ErrValidation,
			"[resource] - failed to parse id: %s",
			key,
		)
	}
	if split[0] == "" {
		return ID{}, errors.Wrapf(
			validate.ErrValidation,
			"[resource] - failed to parse id: %s (empty type)",
			key,
		)
	}
	return ID{Type: Type(split[0]), Key: split[1]}, nil
}

// ParseUUIDKey parses the key of id as a UUID. A malformed key is a validation error.
func ParseUUIDKey(id ID) (uuid.UUID, error) {
	key, err := uuid.Parse(id.Key)
	if err != nil {
		return uuid.Nil(), errors.Wrapf(
			validate.ErrValidation,
			"invalid %s key %q",
			id.Type,
			id.Key,
		)
	}
	return key, nil
}

// nouns holds the words for each type whose own spelling is not its words.
var nouns = map[Type]string{
	TypeCANBus:          "CAN bus",
	TypeCoreLink:        "link",
	TypeEtherCATMaster:  "EtherCAT master",
	TypeEtherCATSlave:   "EtherCAT slave",
	TypeGitRemote:       "Git remote",
	TypeHTTPServer:      "HTTP server",
	TypeICD:             "ICD",
	TypeKafkaCluster:    "Kafka cluster",
	TypeLabjackDevice:   "LabJack device",
	TypeLineplot:        "line plot",
	TypeLogixController: "Logix controller",
	TypeModbusServer:    "Modbus server",
	TypeMqttBroker:      "MQTT broker",
	TypeNIChassis:       "NI chassis",
	TypeNIDevice:        "NI device",
	TypeOPCUAServer:     "OPC UA server",
	TypeRTSPCamera:      "RTSP camera",
	TypeSiftEnvironment: "Sift environment",
	TypeTCPServer:       "TCP server",
	TypeUDPSocket:       "UDP socket",
	TypeWebsocketServer: "WebSocket server",
}

// Noun returns the words for a record of type t, such as "line plot".
func Noun(t Type) string {
	if noun, ok := nouns[t]; ok {
		return noun
	}
	return strings.ReplaceAll(string(t), "_", " ")
}

// Dependents returns the ID of every record that references the entry of table with
// key, as seen by snap. It blocks and fails as gorp.Table.Dependents does.
func Dependents[K gorp.Key, E gorp.Entry[K]](
	ctx context.Context,
	snap gorp.Snapshot,
	table *gorp.Table[K, E],
	key K,
) ([]ID, error) {
	deps, err := table.Dependents(ctx, snap, key)
	if err != nil {
		return nil, err
	}
	return lo.Map(deps, func(d gorp.Dependent, _ int) ID {
		return ID{Type: Type(d.Holder.Table), Key: d.Holder.Key}
	}), nil
}

// Uses returns the ID of every record that holds a use reference to the entry of table
// with key, as seen by snap. It blocks and fails as gorp.Table.Uses does.
func Uses[K gorp.Key, E gorp.Entry[K]](
	ctx context.Context,
	snap gorp.Snapshot,
	table *gorp.Table[K, E],
	key K,
) ([]ID, error) {
	return targetIDs(table.Uses(ctx, snap, key))
}

func targetIDs(targets []gorp.Target, err error) ([]ID, error) {
	if err != nil {
		return nil, err
	}
	return lo.Map(targets, func(t gorp.Target, _ int) ID { return targetID(t) }), nil
}

func targetID(t gorp.Target) ID { return ID{Type: Type(t.Table), Key: t.Key} }
