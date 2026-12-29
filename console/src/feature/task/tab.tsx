// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, query } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Panel as PPanel, Task as Base } from "@synnaxlabs/pluto";
import { errors, unique } from "@synnaxlabs/x";
import { cloneElement } from "react";

import { CAN } from "@/feature/can";
import { CoreLink } from "@/feature/core-link";
import { EtherCAT } from "@/feature/ethercat";
import { HTTP } from "@/feature/http";
import { Kafka } from "@/feature/kafka";
import { LabJack } from "@/feature/labjack";
import { Logix } from "@/feature/logix";
import { Modbus } from "@/feature/modbus";
import { MQTT } from "@/feature/mqtt";
import { NI } from "@/feature/ni";
import { OPCUA } from "@/feature/opcua";
import { PagerDuty } from "@/feature/pagerduty";
import { RTSP } from "@/feature/rtsp";
import { Serial } from "@/feature/serial";
import { Sift } from "@/feature/sift";
import { getIcon, ownedChannelsOf, slavesOf } from "@/feature/task/types";
import { TCP } from "@/feature/tcp";
import { UDP } from "@/feature/udp";
import { WebSocket } from "@/feature/websocket";
import { Panel } from "@/platform/panel";
import type { Task } from "@/platform/task";

const FORMS: Task.Forms = {
  ...CoreLink.Task.FORMS,
  ...EtherCAT.Task.FORMS,
  ...HTTP.Task.FORMS,
  ...Kafka.Task.FORMS,
  ...LabJack.Task.FORMS,
  ...Logix.Task.FORMS,
  ...Modbus.Task.FORMS,
  ...MQTT.Task.FORMS,
  ...NI.Task.FORMS,
  ...OPCUA.Task.FORMS,
  ...PagerDuty.Task.FORMS,
  ...RTSP.Task.FORMS,
  ...Sift.Task.FORMS,
  ...Serial.Task.FORMS,
  ...TCP.Task.FORMS,
  ...UDP.Task.FORMS,
  ...WebSocket.Task.FORMS,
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
    const slaves = slavesOf(corpse.payload);
    if (slaves.length > 0)
      try {
        await client.ethercat.slaves.retrieve(slaves);
      } catch (e) {
        if (!NotFoundError.matches(e)) throw errors.fromUnknown(e);
        throw new Error(
          "The task uses slaves that were deleted. Create the task again.",
          { cause: e },
        );
      }
    // The status goes with the instance, not the row: a restored task has
    // nothing running, so core seeds it as never deployed.
    await client.tasks.create({ ...corpse.payload, status: undefined }, undefined, {
      renameIfTaken: true,
    });
  },
  retrieveProject: async ({ client, key }) =>
    (await client.tasks.retrieve({ key })).project,
  // Only these hooks, so the bundler can drop the rest of the namespace.
  Guard: Panel.createGuard({ useTombstone: Base.useTombstone }),
};
