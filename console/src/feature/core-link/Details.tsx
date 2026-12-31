// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, type status } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Rack } from "@synnaxlabs/pluto";
import type { TimeStamp } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement, ReactNode } from "react";

import type { Problem } from "@/feature/core-link/problems";
import { formatAgo, formatSince, nextMinute } from "@/feature/core-link/since";
import { Core } from "@/platform/core";
import { Page } from "@/platform/page";
import { Settings } from "@/platform/settings";

interface StateEntryProps extends Pick<
  status.Status,
  "name" | "variant" | "message" | "description"
> {
  time?: TimeStamp;
  /** What the person can do about it. */
  action?: ReactNode;
}

/** One Driver or task. It says why and since when only while something is wrong. */
const StateEntry = ({
  name,
  variant,
  message,
  description,
  time,
  action,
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
        {wrong && time != null && (
          <Text.Text color={9}>since {formatSince(time, now)}</Text.Text>
        )}
        {action}
      </Flex.Box>
    </Settings.Entry>
  );
};

/** Says why the page cannot read a linked Core. */
export const LinkProblem = (props: Omit<StateEntryProps, "name">): ReactElement => (
  <Page.Card>
    <StateEntry {...props} name="Link" />
  </Page.Card>
);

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
          time={status?.time}
        />
      ))}
    </Page.Card>
  );
};

interface ProblemsProps {
  problems: Problem[];
}

const Storage = ({ problems }: ProblemsProps): ReactElement | null => {
  const faults = problems.filter(({ kind }) => kind === "storage" || kind === "copies");
  if (faults.length === 0) return null;
  return (
    <Page.Card>
      {faults.map(({ key, since, kind, ...rest }) => (
        <StateEntry
          key={key}
          {...rest}
          name={kind === "copies" ? "Copies" : "Storage"}
          time={since}
        />
      ))}
    </Page.Card>
  );
};

const Tasks = ({ problems }: ProblemsProps): ReactElement | null => {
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

export interface BackupsProps {
  linkKey: link.Key;
}

/** What this Core does to back up a linked one. */
interface Backups {
  last?: TimeStamp;
  /** Whether its task works. Undefined when no task backs up the linked Core. */
  running?: boolean;
}

/** Shows the age of the last backup that this Core keeps of a linked one. */
export const Backups = ({ linkKey }: BackupsProps): ReactElement | null => {
  const now = useNow(nextMinute);
  const { data } = Core.usePoll(async (client): Promise<Backups> => {
    const [backups, tasks] = await Promise.all([
      client.links.backups.retrieve(),
      client.tasks.retrieve({
        where: { type: { eq: link.backup.TASK_TYPE } },
        includeStatus: true,
      }),
    ]);
    const keeps = tasks.find(
      ({ config }) => link.backup.taskConfigZ.safeParse(config).data?.link === linkKey,
    );
    return {
      last: backups.findLast((b) => b.link === linkKey)?.time,
      running: keeps && (keeps.status?.details.running ?? false),
    };
  });
  if (data == null) return null;
  const { last, running } = data;
  const states: string[] = [];
  if (last != null) states.push(formatAgo(last, now));
  if (running === false || (running == null && last != null))
    states.push("Backups stopped");
  else if (last == null) states.push(running === true ? "None yet" : "No backup");
  return (
    <Page.Card>
      <Settings.Entry label="Last backup">
        <Text.Text color={running === true && last != null ? 10 : 9}>
          {states.join(", ")}
        </Text.Text>
      </Settings.Entry>
    </Page.Card>
  );
};

export interface DetailsProps extends PropsWithChildren {
  problems: Problem[];
}

/**
 * What one Core holds: the faults of its storage, its Drivers, the tasks that failed,
 * and its children, which show the service that runs it.
 */
export const Details = ({ problems, children }: DetailsProps): ReactElement => (
  <Flex.Box y gap="huge">
    <Storage problems={problems} />
    <Drivers />
    <Tasks problems={problems} />
    {children}
  </Flex.Box>
);
