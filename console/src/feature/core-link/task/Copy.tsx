// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/core-link/task/Copy.css";

import { link, type Synnax } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { Link, Status as PStatus } from "@synnaxlabs/pluto";
import { deep, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import type { FC, ReactElement } from "react";

import { Sources } from "@/feature/core-link/sources";
import { Holder } from "@/feature/core-link/task/Holder";
import { OpenButton } from "@/feature/core-link/task/OpenButton";
import { Placement } from "@/feature/core-link/task/Placement";
import {
  COPY_SCHEMAS,
  COPY_TYPE,
  type CopySchemas,
  deployCopyConfigZ,
  PROGRESS_KEY_PREFIX,
} from "@/feature/core-link/task/types";
import { CoreLink } from "@/platform/core-link";
import { CSS } from "@/platform/css";
import { Task } from "@/platform/task";

const B = "core-link-copy";

const path = deep.path<Task.Values<CopySchemas>>();

const Properties = () => <CoreLink.Select path={path.config.link} />;

type Start = "all" | "time";

const FromField = (): ReactElement => (
  <PForm.Field<TimeStamp> path={path.config.from} label="From" padHelpText={false}>
    {({ value, onChange, preview }) => {
      // The form clones the config, which leaves a plain object of the time.
      const from = new TimeStamp(value);
      const start: Start = from.isZero ? "all" : "time";
      return (
        <Flex.Box x align="center" wrap>
          <Select.Buttons<Start>
            value={start}
            onChange={(next: Start) =>
              onChange(next === "all" ? TimeStamp.ZERO : TimeStamp.now())
            }
            preview={preview}
          >
            <Select.Item<Start> itemKey="all">All stored data</Select.Item>
            <Select.Item<Start> itemKey="time">A time</Select.Item>
          </Select.Buttons>
          {start === "time" && (
            <Input.DateTime
              value={String(from.valueOf())}
              onChange={(next) => onChange(new TimeStamp(next))}
              bound="start"
              preview={preview}
            />
          )}
        </Flex.Box>
      );
    }}
  </PForm.Field>
);

const { useResult: useProgressResult } = PStatus.createRetrieve(link.copy.detailsZ);

interface ProgressProps {
  /** The link to the Core that gets the copy, with its status. */
  link: link.Link;
  /** The cluster key of that Core. */
  there: string;
}

// The Core saves the progress now and then, so a copy that keeps up looks this old.
const KEEPS_UP = TimeSpan.seconds(30);

interface NewestProps {
  children: TimeStamp;
}

const Newest = ({ children: newest }: NewestProps): ReactElement => {
  const limit = newest.add(KEEPS_UP);
  const now = useNow((now) => (limit.after(now) ? limit : null));
  if (limit.after(now))
    return (
      <Text.Text color={9}>
        Newest value copied less than {KEEPS_UP.toString()} ago
      </Text.Text>
    );
  return (
    <Text.Text color={9}>
      Newest value copied
      <Telem.Text.TimeSpanSince el="span" level="p" format="semantic">
        {newest}
      </Telem.Text.TimeSpanSince>
      ago
    </Text.Text>
  );
};

/** Names another task that already copies to the Core. */
const OtherCopy = ({ link: target, there }: ProgressProps): ReactElement | null => {
  const key = PForm.useFieldValue(path.key);
  const { data } = useProgressResult({ key: `${PROGRESS_KEY_PREFIX}${there}` });
  if (data == null || data.details.task === key) return null;
  const { task, link: through } = data.details;
  return <Holder taskKey={task} through={through} there={target.name} />;
};

const Progress = ({ link: target, there }: ProgressProps): ReactElement | null => {
  const key = PForm.useFieldValue(path.key);
  const { data } = useProgressResult({ key: `${PROGRESS_KEY_PREFIX}${there}` });
  // Another task can have copied to that Core before this one.
  if (data == null || data.details.task !== key) return null;
  const { positions, start } = data.details;
  const newest = positions.reduce(
    (max, { sent }) => TimeStamp.max(max, sent),
    TimeStamp.ZERO,
  );
  return (
    <PForm.Section title="Progress">
      <Status.Summary status={data} center={false} />
      {newest.after(start) && <Newest>{newest}</Newest>}
      <Flex.Box x>
        <OpenButton link={target} clusterKey={there} />
      </Flex.Box>
    </PForm.Section>
  );
};

const Form: FC = () => {
  const { data } = Link.useResult({ key: PForm.useFieldValue(path.config.link) });
  // The link keeps the key of the other Core while it is down, so the progress stays.
  const there = data?.status?.details.cluster;
  const target = data != null && there != null ? { link: data, there } : null;
  return (
    <div className={CSS.B(B)}>
      <Sources.Field path={path.config.sources} />
      <PForm.Sections className={CSS.BE(B, "details")}>
        {target != null && <OtherCopy {...target} />}
        <PForm.Section title="Data">
          <FromField />
          <PForm.CheckboxField
            path={path.config.keepsDeleted}
            label="Deleted samples"
            padHelpText={false}
            helpText="Keep samples there that are deleted here"
          />
        </PForm.Section>
        <Placement />
        {target != null && <Progress {...target} />}
      </PForm.Sections>
    </div>
  );
};

const onConfigure: Task.OnConfigure<CopySchemas["config"]> = async (
  _client: Synnax,
  config,
) => [config, 0];

export const Copy = Task.wrapForm({
  Properties,
  Form,
  schemas: COPY_SCHEMAS,
  deployConfigZ: deployCopyConfigZ,
  type: COPY_TYPE,
  onConfigure,
});
