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
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Access, Arc, Calculation, Resource, Task } from "@synnaxlabs/pluto";
import type { ReactElement, ReactNode } from "react";

import type { Source } from "@/feature/channel/sources";
import { Channel } from "@/platform/channel";
import { Code } from "@/platform/code";
import { CSS } from "@/platform/css";
import { RecordPage } from "@/platform/record-page";
import { Search } from "@/platform/search";
import { Task as PlatformTask } from "@/platform/task";
import { Tree } from "@/platform/tree";

const useRecord = (id: resource.ID): resource.Resource | undefined =>
  Resource.useResultMultiple({ ids: [id] }).data?.[0];

interface PointProps {
  point: channel.Point;
}

const DeviceName = ({ id }: { id: resource.ID }): string => useRecord(id)?.name ?? "";

/** The device and the port, such as "DAQ left ai0". */
const Point = ({ point: { device, address, disabled } }: PointProps): ReactElement => (
  <Text.Text level="small" color={9} overflow="fade">
    {device != null && <DeviceName id={device} />} {address}
    {disabled && ", disabled"}
  </Text.Text>
);

interface EntryProps {
  record: resource.Resource;
  icon: ReactNode;
  /** Shows right after the name. */
  mark?: ReactNode;
  points?: channel.Point[];
  /** Shows at the right edge. */
  children: ReactNode;
}

/** An entry drawn as an item of the Tasks toolbar. A click opens its record. */
const Entry = ({
  record,
  icon,
  mark,
  points = [],
  children,
}: EntryProps): ReactElement => {
  const Item = Tree.useItems()[record.id.type] ?? Tree.DefaultItem;
  const content = (
    <>
      <span className={CSS.BE("channel-overview", "entry-icon")}>{icon}</span>
      <span className={CSS.BE("channel-overview", "entry-body")}>
        <span className={CSS.BE("channel-overview", "entry-name")}>
          <Text.Text el="span" weight={500} color={10} overflow="fade">
            {record.name}
          </Text.Text>
          {mark}
        </span>
        {points.map((point, i) => (
          <Point key={i} point={point} />
        ))}
      </span>
      <span className={CSS.BE("channel-overview", "entry-end")}>{children}</span>
    </>
  );
  // A target with no key, so a right click opens no channel menu here.
  const className = CSS.cls(CSS.BE("channel-overview", "entry"), Menu.CONTEXT_TARGET);
  if (!Item.selectable) return <div className={className}>{content}</div>;
  return (
    <Item.OnSelect>
      {(open) => (
        <Button.Button
          variant="text"
          full="x"
          justify="start"
          className={className}
          onClick={() => open(record)}
        >
          {content}
        </Button.Button>
      )}
    </Item.OnSelect>
  );
};

/** Marks a task whose changes are not deployed, as the Tasks toolbar does. */
const Drifted = (): ReactElement => (
  <Tooltip.Dialog>
    <Text.Text level="small">Configuration changed since deploy</Text.Text>
    <Text.Text level="small" status="warning">
      <Icon.Refresh />
    </Text.Text>
  </Tooltip.Dialog>
);

const TaskEntry = ({ id, points }: Source): ReactElement | null => {
  const { getIcon } = PlatformTask.useRegistry();
  const record = useRecord(id);
  const tsk = Task.useResult({ key: id.key }).data;
  if (record == null) return null;
  const status = tsk?.status;
  return (
    <Entry
      record={record}
      icon={getIcon(tsk?.type ?? "")}
      mark={tsk != null && task.drifted(tsk.payload) && <Drifted />}
      points={points}
    >
      {status != null && (
        // The task shows why it failed, so the entry gives only the state.
        <Search.TaskState
          status={{ ...status, description: "" }}
          running={status.details.running}
        />
      )}
    </Entry>
  );
};

const RecordEntry = ({ id }: Source): ReactElement | null => {
  const Item = Tree.useItems()[id.type] ?? Tree.DefaultItem;
  const record = useRecord(id);
  if (record == null) return null;
  return (
    <Entry record={record} icon={Item.icon(record)}>
      <Text.Text level="small" color={9}>
        {Item.typeName}
      </Text.Text>
    </Entry>
  );
};

interface RecordsProps {
  title: string;
  icon: Icon.ReactElement;
  records: Source[];
}

/** The tasks and other records at one end of a channel. */
export const Records = ({ title, icon, records }: RecordsProps): ReactElement => (
  <RecordPage.Section title={title} icon={icon}>
    <div className={CSS.BE("channel-overview", "entries")}>
      {records.map((record) => {
        const key = resource.idToString(record.id);
        return record.id.type === "task" ? (
          <TaskEntry key={key} {...record} />
        ) : (
          <RecordEntry key={key} {...record} />
        );
      })}
    </div>
  </RecordPage.Section>
);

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
