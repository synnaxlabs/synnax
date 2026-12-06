// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Panel as PPanel, Task as Base } from "@synnaxlabs/pluto";
import { unique } from "@synnaxlabs/x";
import { cloneElement } from "react";

import { CAN } from "@/feature/can";
import { EtherCAT } from "@/feature/ethercat";
import { HTTP } from "@/feature/http";
import { Kafka } from "@/feature/kafka";
import { LabJack } from "@/feature/labjack";
import { Modbus } from "@/feature/modbus";
import { MQTT } from "@/feature/mqtt";
import { NI } from "@/feature/ni";
import { OPCUA } from "@/feature/opcua";
import { PagerDuty } from "@/feature/pagerduty";
import { Serial } from "@/feature/serial";
import { Sift } from "@/feature/sift";
import { devicesOf, getIcon, ownedChannelsOf } from "@/feature/task/types";
import { TCP } from "@/feature/tcp";
import { UDP } from "@/feature/udp";
import { Panel } from "@/platform/panel";
import type { Task } from "@/platform/task";

const FORMS: Task.Forms = {
  ...EtherCAT.Task.FORMS,
  ...HTTP.Task.FORMS,
  ...Kafka.Task.FORMS,
  ...LabJack.Task.FORMS,
  ...Modbus.Task.FORMS,
  ...MQTT.Task.FORMS,
  ...NI.Task.FORMS,
  ...OPCUA.Task.FORMS,
  ...PagerDuty.Task.FORMS,
  ...Sift.Task.FORMS,
  ...Serial.Task.FORMS,
  ...TCP.Task.FORMS,
  ...UDP.Task.FORMS,
  ...CAN.Task.FORMS,
};

const Content: Panel.Content = () => {
  const { key } = PPanel.useTabResource();
  const { type } = Base.use({ key });
  const Form = FORMS[type];
  if (Form == null)
    return (
      <Status.Summary
        variant="error"
        message={`No editor for task type ${type}`}
        center
      />
    );
  return <Form taskKey={key} />;
};

const Name: Panel.TabName = ({ allowRename = true, ...rest }) => {
  const tabKey = PPanel.useTabKey();
  const resource = PPanel.useTabResource();
  const { key } = resource;
  Base.useEnsure({ key });
  const name = Base.useName({ key });
  const { data } = Base.useResult({ key });
  const { update: rename } = Base.useRename();
  const canRename = Access.useUpdateGranted(resource);
  return (
    <>
      {getIcon(data?.type ?? "")}
      <Text.MaybeEditable
        id={Panel.tabNameID(tabKey)}
        value={name}
        overflow="fade"
        disabled={!allowRename || !canRename}
        onChange={(name) => rename({ key, name })}
        {...rest}
      />
    </>
  );
};

const Icon: Panel.TabIcon = (props) => {
  const { key } = PPanel.useTabResource();
  const { data } = Base.useResult({ key });
  return cloneElement(getIcon(data?.type ?? ""), props);
};

export const TAB: Panel.Tab = {
  title: "Task",
  Content,
  Name,
  Icon,
  iconKey: "task",
  restore: async ({ client, resource }) => {
    const corpse = query.requireCorpse(client.tasks.watch(resource.key).getCached());
    const owned = unique.unique(ownedChannelsOf(corpse.payload));
    if (owned.length > 0) {
      const kept = await client.channels.retrieve({ where: { key: { in: owned } } });
      if (kept.length < owned.length)
        throw new Error(
          "The task uses channels that were deleted. Create the task again.",
        );
    }
    const devices = devicesOf(corpse.payload);
    if (devices.length > 0) {
      const kept = await client.devices.retrieve(query.keysRequest(devices));
      if (kept.length < devices.length)
        throw new Error(
          "The task uses devices that were deleted. Create the task again.",
        );
    }
    // The status goes with the instance, not the row: a restored task has
    // nothing running, so core seeds it as never deployed.
    await client.tasks.create({ ...corpse.payload, status: undefined });
  },
  // Only these hooks, so the bundler can drop the rest of the namespace.
  Guard: Panel.createGuard({ useTombstone: Base.useTombstone }),
};
