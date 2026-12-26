// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, resource, task } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Arc, Calculation, Resource, Task } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Option, Switch, useOption } from "@/feature/channel/overview/options";
import type { Source as SourceRecord } from "@/feature/channel/overview/sources";
import { Channel } from "@/platform/channel";
import { Code } from "@/platform/code";
import { CSS } from "@/platform/css";
import { RecordPage } from "@/platform/record-page";
import { Search } from "@/platform/search";
import { Tree } from "@/platform/tree";

const VALUE_CLASS = CSS.BE("record-page", "field-value");

interface RecordProps {
  id: resource.ID;
}

/** The name of a record. A click opens a record that has a tab or a dialog. */
const Record = ({ id }: RecordProps): ReactElement | null => {
  const r = Resource.useResultMultiple({ ids: [id] }).data?.[0];
  const Item = Tree.useItems()[id.type] ?? Tree.DefaultItem;
  if (r == null) return null;
  const content = (
    <>
      {Item.icon(r)}
      <Text.Text el="span" overflow="fade">
        {r.name}
      </Text.Text>
    </>
  );
  if (!Item.selectable)
    return (
      <Text.Text gap="small" className={CSS.BE("channel-overview", "record")}>
        {content}
      </Text.Text>
    );
  return (
    <Item.OnSelect>
      {(open) => (
        <Button.Button
          variant="text"
          gap="small"
          tooltip={`Open ${r.name}`}
          className={CSS.BE("channel-overview", "open")}
          onClick={() => open(r)}
        >
          {content}
        </Button.Button>
      )}
    </Item.OnSelect>
  );
};

const Point = ({ device, address, disabled }: channel.Point): ReactElement => (
  <RecordPage.Field
    name={
      <RecordPage.FieldName>{device == null ? "Port" : "Device"}</RecordPage.FieldName>
    }
  >
    <div className={CSS.cls(VALUE_CLASS, CSS.BE("channel-overview", "line"))}>
      {device != null && <Record id={device} />}
      {address !== "" && (
        <Text.Text color={9} overflow="fade">
          {address}
        </Text.Text>
      )}
      {disabled && <Text.Text color={9}>Disabled in the task</Text.Text>}
    </div>
  </RecordPage.Field>
);

const TaskState = ({ taskKey }: { taskKey: task.Key }): ReactElement | null => {
  const tsk = Task.useResult({ key: taskKey }).data;
  if (tsk?.status == null) return null;
  return (
    <>
      <Search.TaskState status={tsk.status} running={tsk.status.details.running} />
      {task.drifted(tsk.payload) && <Search.Drifted />}
    </>
  );
};

const TaskField = ({ id }: RecordProps): ReactElement => (
  <RecordPage.Field name={<RecordPage.FieldName>Task</RecordPage.FieldName>}>
    <div className={CSS.cls(VALUE_CLASS, CSS.BE("channel-overview", "line"))}>
      <Record id={id} />
      <TaskState taskKey={id.key} />
    </div>
  </RecordPage.Field>
);

const LABELS: Partial<Record<resource.Type, string>> = {
  arc: "Automation",
  device: "Device",
};

const RecordField = ({ id }: RecordProps): ReactElement => (
  <RecordPage.Field
    name={<RecordPage.FieldName>{LABELS[id.type] ?? "Record"}</RecordPage.FieldName>}
  >
    <div className={CSS.cls(VALUE_CLASS, CSS.BE("channel-overview", "line"))}>
      <Record id={id} />
    </div>
  </RecordPage.Field>
);

const Entry = ({ id, points }: SourceRecord): ReactElement => {
  if (id.type !== "task") return <RecordField id={id} />;
  return (
    <>
      {points.map((point, i) => (
        <Point key={i} {...point} />
      ))}
      <TaskField id={id} />
    </>
  );
};

interface HardwareProps {
  title: string;
  icon: Icon.ReactElement;
  records: SourceRecord[];
}

/** The devices and tasks at one end of a channel. */
export const Records = ({ title, icon, records }: HardwareProps): ReactElement => {
  const option = useOption();
  return (
    <RecordPage.Section title={title} icon={icon} actions={<Switch />}>
      {option === 0 ? (
        records.map((record) => (
          <RecordPage.Fields key={resource.idToString(record.id)}>
            <Entry {...record} />
          </RecordPage.Fields>
        ))
      ) : (
        <Option records={records} />
      )}
    </RecordPage.Section>
  );
};

interface CalculationProps {
  ch: channel.Channel;
}

/** The expression that writes a calculated channel. */
export const CalculationSection = ({ ch }: CalculationProps): ReactElement | null => {
  const { calculation: key } = ch.payload;
  const calculation = Calculation.useResult(key == null ? null : { key }).data;
  const canEdit = Access.useUpdateGranted(channel.resourceID(ch.key));
  const openCalculated = Channel.useCalculatedModal();
  if (calculation == null) return null;
  return (
    <RecordPage.Section
      title="Calculation"
      icon={<Icon.Calculation />}
      actions={
        canEdit &&
        channel.isCalculationReadable(ch.payload) && (
          <Button.Button
            variant="text"
            size="small"
            textColor={9}
            tooltip="Edit calculation"
            tooltipLocation="left"
            onClick={() => openCalculated({ channelKey: ch.key })}
          >
            <Icon.Edit />
          </Button.Button>
        )
      }
    >
      <div className={CSS.BE("channel-overview", "code")}>
        <Code.Preview code={calculation.expression} language={Arc.NAME} />
      </div>
    </RecordPage.Section>
  );
};
