// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { link, status, Synnax } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Rack } from "@synnaxlabs/pluto";
import { TimeStamp } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement } from "react";

import type { Problem } from "@/feature/core-link/problems";
import { formatAgo, formatSince, nextMinute } from "@/feature/core-link/since";
import { Core } from "@/platform/core";
import { Page } from "@/platform/page";
import { Settings } from "@/platform/settings";

interface StateEntryProps extends Pick<
  status.Status,
  "name" | "variant" | "message" | "description" | "time"
> {}

/** One Driver or task. It says why and since when only while something is wrong. */
const StateEntry = ({
  name,
  variant,
  message,
  description,
  time,
}: StateEntryProps): ReactElement => {
  const now = useNow(nextMinute);
  const wrong = variant === "error" || variant === "warning";
  return (
    <Settings.Entry
      label={name}
      description={
        wrong && (
          <Status.Description level="small" color={9}>
            {description}
          </Status.Description>
        )
      }
    >
      <Flex.Box x align="center" gap="small">
        <Text.Text status={variant}>{message}</Text.Text>
        {wrong && <Text.Text color={9}>since {formatSince(time, now)}</Text.Text>}
      </Flex.Box>
    </Settings.Entry>
  );
};

const Drivers = (): ReactElement | null => {
  const { data, status, variant } = Rack.useResultMultiple({ includeStatus: true });
  if (variant === "error") return <Status.Summary level="small" status={status} />;
  if (data == null || data.length === 0) return null;
  return (
    <Page.Card title="Drivers">
      {data.map(({ key, name, status }) => (
        <StateEntry
          key={key}
          name={name}
          variant={status?.variant ?? "disabled"}
          message={status?.message ?? "Unknown"}
          description={status?.description ?? ""}
          time={status?.time ?? TimeStamp.ZERO}
        />
      ))}
    </Page.Card>
  );
};

interface TasksProps {
  problems: Problem[];
}

const Tasks = ({ problems }: TasksProps): ReactElement | null => {
  const tasks = problems.filter(({ kind }) => kind === "task");
  if (tasks.length === 0) return null;
  return (
    <Page.Card title="Tasks with a problem">
      {tasks.map(({ key, since, ...rest }) => (
        <StateEntry key={key} {...rest} time={since} />
      ))}
    </Page.Card>
  );
};

export interface KeptBackupProps {
  linkKey: link.Key;
}

const retrieveBackups = async (client: Synnax): Promise<link.backup.Backup[]> =>
  await client.links.backups.retrieve();

/** The newest backup that this Core keeps of a linked one. Shows nothing without one. */
export const KeptBackup = ({ linkKey }: KeptBackupProps): ReactElement | null => {
  const now = useNow(nextMinute);
  const { data } = Core.usePoll(retrieveBackups);
  const last = data?.findLast(({ link }) => link === linkKey);
  if (last == null) return null;
  return (
    <Page.Card>
      <Settings.Entry label="Last backup kept on this Core">
        <Text.Text color={10}>{formatAgo(last.time, now)}</Text.Text>
      </Settings.Entry>
    </Page.Card>
  );
};

export interface DetailsProps extends PropsWithChildren {
  problems: Problem[];
}

/**
 * What one Core holds: its Drivers, the tasks that failed, and its children, which show
 * the service that runs it.
 */
export const Details = ({ problems, children }: DetailsProps): ReactElement => (
  <Flex.Box y gap="huge">
    <Drivers />
    <Tasks problems={problems} />
    {children}
  </Flex.Box>
);
