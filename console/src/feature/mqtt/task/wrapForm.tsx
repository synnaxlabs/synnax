// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { mqtt } from "@synnaxlabs/client";
import type { FC } from "react";

import { Broker } from "@/feature/mqtt/broker";
import { type StoredBroker, storedBrokerOf } from "@/feature/mqtt/task/stored";
import type { Device } from "@/platform/device";

/**
 * Wraps the body of a task form that renders against the broker of the task, with the
 * channels that the broker binds. Until the task has a broker, the wrapper offers to
 * select or connect one.
 */
export const wrapForm = (Content: FC<Device.TaskFormContentProps<StoredBroker>>) => {
  const Stored = ({ device }: Device.TaskFormContentProps<mqtt.broker.Broker>) => (
    <Content device={storedBrokerOf(device)} />
  );
  return Broker.wrapTaskForm(Stored);
};
