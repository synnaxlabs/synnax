// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package alamos

import (
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// ReportProvider returns a Report that describes it, such as its config.
type ReportProvider interface {
	// Report generates and returns a Report.
	Report() Report
}

// ReporterConfig is the configuration for a Reporter.
type ReporterConfig struct {
	// Filter must be non-nil. The Reporter does not call it.
	//
	// [REQUIRED]
	Filter EnvironmentFilter
}

var _ config.Config[ReporterConfig] = ReporterConfig{}

// Validate implements config.Config.
func (r ReporterConfig) Validate() error {
	v := validate.New()
	v.NotNil("filter", r.Filter)
	return v.Error()
}

// Override implements config.Config.
func (r ReporterConfig) Override(other ReporterConfig) ReporterConfig {
	r.Filter = override.Nil(r.Filter, other.Filter)
	return r
}

// Reporter is the reporter of an Instrumentation. It holds no reports. A part that has
// a Report implements ReportProvider.
type Reporter struct{}

// NewReporter instantiates a new Reporter using the given configurations. If no
// configurations are provided, the function will return an error. To use a no-op
// reporter, pass a nil pointer.
func NewReporter(configs ...ReporterConfig) (*Reporter, error) {
	if _, err := config.New(ReporterConfig{}, configs...); err != nil {
		return nil, err
	}
	return &Reporter{}, nil
}

// Report is key-value metadata that describes a part of a service. All values must
// be JSON-serializable. Use snake_case for keys.
type Report map[string]any

// ZapFields generates a set of zap.Fields that can be used to log the report.
func (r Report) ZapFields() []zap.Field { return r.zapFields("") }

func (r Report) zapFields(prefix string) []zap.Field {
	args := make([]zap.Field, 0, len(r))
	for k, v := range r {
		if v, ok := v.(Report); ok {
			args = append(args, v.zapFields(prefix+k+".")...)
			continue
		}
		args = append(args, zap.Any(prefix+k, v))
	}
	return args
}

func (r *Reporter) sub() *Reporter {
	if r == nil {
		return nil
	}
	return &Reporter{}
}
