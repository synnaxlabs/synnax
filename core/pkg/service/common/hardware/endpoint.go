// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package hardware

import (
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// EndpointConfig is the configuration for opening the service of one kind of endpoint
// record, such as a Kafka cluster, that racks connect to with a login and TLS.
type EndpointConfig struct {
	// DB is the database the records are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status stores the status of each record.
	//
	// [REQUIRED]
	Status *status.Service
	// Secret holds the password or API key of each record.
	//
	// [REQUIRED]
	Secret *secret.Service
	// Certificate holds the TLS certificates of each record.
	//
	// [REQUIRED]
	Certificate *certificate.Service
	// Rack holds the racks that connect to the records.
	//
	// [REQUIRED]
	Rack *rack.Service
	// Signals publishes the set, delete, and action set channels of the records, such
	// as sy_kafka_cluster_set, sy_kafka_cluster_delete, and
	// sy_kafka_cluster_action_set.
	//
	// [OPTIONAL]
	Signals *signals.Provider
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var _ config.Config[EndpointConfig] = EndpointConfig{}

// Override implements config.Config.
func (c EndpointConfig) Override(other EndpointConfig) EndpointConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Status = override.Nil(c.Status, other.Status)
	c.Secret = override.Nil(c.Secret, other.Secret)
	c.Certificate = override.Nil(c.Certificate, other.Certificate)
	c.Rack = override.Nil(c.Rack, other.Rack)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements config.Config.
func (c EndpointConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	v.NotNil("secret", c.Secret)
	v.NotNil("certificate", c.Certificate)
	v.NotNil("rack", c.Rack)
	return v.Error()
}
