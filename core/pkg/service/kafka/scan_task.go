// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka

import (
	"context"

	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

const (
	// testConnectionCommand tests a connection to the cluster that its arguments
	// describe, one stage at a time.
	testConnectionCommand = "test_connection"
	// browseCommand lists the topics of a cluster.
	browseCommand = "browse"
	// sampleCommand reads records from topics of a cluster and infers their shapes.
	sampleCommand = "sample"
)

// browse answers a browse command for the cluster of conn.
func browse(ctx context.Context, conn probeConnection) (msgpack.EncodedJSON, error) {
	topics, err := browseTopics(ctx, conn)
	if err != nil {
		return nil, err
	}
	kept, truncated, err := driver.Fit(browseResult{}, [][]browsedTopic{topics})
	if err != nil {
		return nil, err
	}
	return msgpack.NewEncodedJSON(browseResult{Topics: kept[0], Truncated: truncated})
}

// sample answers a sample command for the cluster of conn.
func sample(
	ctx context.Context,
	conn probeConnection,
	opts sampleOptions,
) (msgpack.EncodedJSON, error) {
	res, err := sampleTopics(ctx, conn, opts)
	if err != nil {
		return nil, err
	}
	return msgpack.NewEncodedJSON(res)
}

// unmarshalArgs decodes the arguments of cmd into args.
func unmarshalArgs(cmd task.Command, args any) error {
	if err := cmd.Args.Unmarshal(args); err != nil {
		return errors.Wrapf(validate.ErrValidation, "invalid arguments: %s", err)
	}
	return nil
}

func validateScanConfig(cfg *ScanConfig) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if cfg.Rate.Period() <= 0 {
		return validate.PathedError(
			validate.Errorf("the scan rate %v is too high", cfg.Rate), "rate",
		)
	}
	return nil
}

// configureScan returns the scan task of t, and whether the factory starts it.
func (f *factory) configureScan(t task.Task) (*driver.ScanTask, bool, error) {
	var cfg ScanConfig
	if err := t.Config.Unmarshal(&cfg); err != nil {
		return nil, false, err
	}
	if err := validateScanConfig(&cfg); err != nil {
		return nil, false, err
	}
	st, err := driver.NewScanTask(driver.ScanTaskConfig[
		cluster.Key,
		cluster.Cluster,
		*cluster.Cluster,
		cluster.StatusDetails,
	]{
		Instrumentation:    f.cfg.Child("scan"),
		Scanner:            clusterScanner{cfg: f.cfg, rack: *t.Rack},
		DB:                 f.cfg.DB,
		Status:             f.cfg.Status,
		Channel:            f.cfg.Channel,
		Resources:          clusterResources(f.cfg.Clusters, *t.Rack),
		ReachableMessage:   "Cluster connected",
		UnreachableMessage: "Failed to connect",
		Task:               t,
		Interval:           cfg.Rate.Period().Duration(),
	})
	if err != nil {
		return nil, false, err
	}
	return st, !cfg.Disabled, nil
}
