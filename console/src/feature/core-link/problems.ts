// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, rack, type status, type Synnax, task } from "@synnaxlabs/client";
import { sync, TimeSpan, type TimeStamp } from "@synnaxlabs/x";

/** A busy link is slow at times, and that is no problem that a person must see. */
const LIMIT = TimeSpan.seconds(4);

/** The Core sets a status under this key for each fault of its own storage. */
const STORAGE_FAULT = "storage_fault/";

/** Something on a Core that needs a person. */
export interface Problem extends Pick<
  status.Status,
  "key" | "name" | "message" | "description"
> {
  variant: "error" | "warning";
  since: TimeStamp;
  /** What has the problem. */
  kind: "storage" | "copies" | "rack" | "task";
}

const kindOf = ({ key, owner }: status.Status): Problem["kind"] | null => {
  if (key.startsWith("copies/")) return "copies";
  if (key.startsWith(STORAGE_FAULT)) return "storage";
  if (owner?.type === rack.TYPE_RESOURCE_ID.type) return "rack";
  if (owner?.type === task.TYPE_RESOURCE_ID.type) return "task";
  return null;
};

/** The key of the Driver that holds a task, or an empty text. */
const rackOf = (stat: status.Status): string =>
  task.statusZ().safeParse(stat).data?.details.rack?.toString() ?? "";

const KINDS: Problem["kind"][] = ["storage", "copies", "rack", "task"];

/** Puts data that is not saved first, and a stopped Driver before the tasks on it. */
const compare = (a: Problem, b: Problem): number => {
  if (a.variant !== b.variant) return a.variant === "error" ? -1 : 1;
  const kind = KINDS.indexOf(a.kind) - KINDS.indexOf(b.kind);
  if (kind !== 0) return kind;
  return Number(b.since.valueOf() - a.since.valueOf());
};

/** The Core copies data by itself, so a person does not see its tasks for that. */
const retrieveCopyTasks = async (
  client: Synnax,
  bad: status.Status[],
): Promise<Set<string>> => {
  const keys = bad.flatMap(({ owner }) =>
    owner?.type === task.TYPE_RESOURCE_ID.type ? owner.key : [],
  );
  if (keys.length === 0) return new Set();
  const copies = await client.tasks.retrieve({
    where: { key: { in: keys }, type: { eq: link.copy.TASK_TYPE } },
  });
  return new Set(copies.map(({ key }) => key));
};

interface Bad {
  statuses: status.Status[];
  copyTasks: Set<string>;
}

const retrieveBad = async (client: Synnax): Promise<Bad> => {
  const read = async (): Promise<Bad> => {
    const statuses = await client.statuses.retrieve({
      where: { variant: { in: ["error", "warning"] } },
    });
    return { statuses, copyTasks: await retrieveCopyTasks(client, statuses) };
  };
  return await sync.withTimeout(
    read(),
    LIMIT,
    () => new Error(`The Core did not answer within ${LIMIT.toString()}.`),
  );
};

/**
 * Reads what needs a person on a Core, the worst first. It leaves out each task on a
 * Driver that has a problem itself: that is one problem. It also leaves out the tasks
 * that copy data to other Cores.
 * @throws if the Core does not answer within four seconds.
 */
export const retrieveProblems = async (client: Synnax): Promise<Problem[]> => {
  const { statuses: bad, copyTasks } = await retrieveBad(client);
  const down = new Set(
    bad.flatMap(({ owner }) =>
      owner?.type === rack.TYPE_RESOURCE_ID.type ? owner.key : [],
    ),
  );
  return bad
    .flatMap((stat): Problem[] => {
      const { key, name, message, description, variant, time } = stat;
      const kind = kindOf(stat);
      if (kind == null || (variant !== "error" && variant !== "warning")) return [];
      if (kind === "task" && down.has(rackOf(stat))) return [];
      if (kind === "task" && copyTasks.has(stat.owner?.key ?? "")) return [];
      return [{ key, name, message, description, variant, since: time, kind }];
    })
    .sort(compare);
};
