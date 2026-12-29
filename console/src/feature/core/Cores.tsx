// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/core/Cores.css";

import { core } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Access } from "@synnaxlabs/pluto";
import { semver, TimeSpan, type TimeStamp } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Origin } from "@/platform/origin";
import { Page } from "@/platform/page";
import { Version } from "@/platform/version";

const COLUMNS: List.Column[] = [
  { name: "Name", width: "minmax(28rem, 1fr)" },
  { name: "Status", width: "minmax(26rem, 1fr)" },
  { name: "Version", width: "minmax(26rem, 1fr)" },
  { name: "Disk", width: "20rem" },
];
const BACKUP_COLUMN: List.Column = { name: "Backup", width: "16rem" };

const DISK_SOON = TimeSpan.days(14);
const BACKUP_OLD = TimeSpan.days(7);

const many = (n: number, unit: string): string => `${n} ${unit}${n === 1 ? "" : "s"}`;

/** @returns a span as people say it: "9 days", "7 weeks", "5 months", "2 years". */
const formatSpan = (span: TimeSpan): string => {
  const days = Math.floor(span.days);
  if (days < 1) return many(Math.max(1, Math.floor(span.hours)), "hour");
  if (days < 21) return many(days, "day");
  if (days < 63) return many(Math.round(days / 7), "week");
  if (days < 700) return many(Math.round(days / 30), "month");
  return many(Math.round(days / 365), "year");
};

/** Whether a release is so old that it may not work with the newest one. */
const isVersionOld = (version?: string, newest?: string): boolean =>
  version != null &&
  newest != null &&
  semver.compare(version, newest, { patchIgnored: true }) < 0;

const isDiskLow = (disk: Origin.Disk | undefined, now: TimeStamp): boolean =>
  disk != null && disk.full.span(now).lessThan(DISK_SOON);

const isBackupOld = (backup: TimeStamp | undefined, now: TimeStamp): boolean =>
  backup != null && backup.span(now).greaterThan(BACKUP_OLD);

const Unknown = (): ReactElement => (
  <Flex.Box x>
    <Text.Text color={9}>-</Text.Text>
  </Flex.Box>
);

interface VersionCellProps {
  version?: string;
  newest?: string;
}

const VersionCell = ({ version, newest }: VersionCellProps): ReactElement => {
  if (version == null) return <Unknown />;
  const behind = newest != null && semver.compare(version, newest) < 0;
  return (
    <Flex.Box x align="center" gap="medium">
      <Text.Text
        color={10}
        status={isVersionOld(version, newest) ? "warning" : undefined}
      >
        {Version.format(version)}
      </Text.Text>
      {behind && (
        <Text.Text level="small" color={9}>
          {Version.format(newest)} available
        </Text.Text>
      )}
    </Flex.Box>
  );
};

interface ItemProps {
  item: Origin.Core;
  here?: boolean;
  newest?: string;
  now: TimeStamp;
  showBackup: boolean;
}

const Item = ({
  item,
  here = false,
  newest,
  now,
  showBackup,
}: ItemProps): ReactElement => {
  // The line says how the Core is reached. What is wrong on its test stand is not here.
  const reached: Origin.Core =
    item.state === "connected" ? { ...item, problem: undefined } : item;
  const { name, version, disk, backup } = item;
  const left = disk?.full.span(now);
  const age = backup?.span(now);
  return (
    <div className={CSS.BE("cores", "item")}>
      <List.Cells>
        <List.Cell>
          <Flex.Box x align="center" gap="small">
            <Status.Indicator variant={Origin.variantOf(reached)} />
            <Text.Text overflow="fade">{name}</Text.Text>
            {here && (
              <Text.Text level="small" color={9}>
                This Core
              </Text.Text>
            )}
          </Flex.Box>
        </List.Cell>
        <List.Cell>
          <Origin.State core={reached} />
        </List.Cell>
        <List.Cell>
          <VersionCell version={version} newest={newest} />
        </List.Cell>
        <List.Cell>
          {left == null ? (
            <Unknown />
          ) : (
            <Tooltip.Dialog>
              {disk?.size}
              <Text.Text
                color={10}
                status={isDiskLow(disk, now) ? "warning" : undefined}
              >
                Full in {formatSpan(left)}
              </Text.Text>
            </Tooltip.Dialog>
          )}
        </List.Cell>
        {showBackup && (
          <List.Cell>
            {backup == null || age == null ? (
              <Unknown />
            ) : (
              <Tooltip.Dialog>
                {Origin.formatWhen(backup, now)}
                <Text.Text
                  color={10}
                  status={isBackupOld(backup, now) ? "warning" : undefined}
                >
                  {formatSpan(age)} ago
                </Text.Text>
              </Tooltip.Dialog>
            )}
          </List.Cell>
        )}
      </List.Cells>
    </div>
  );
};

/** One line for each Core: how it is reached, its version, its disk, and its backup. */
export const Cores = (): ReactElement | null => {
  const isPrototype = Origin.usePrototype();
  const here = Origin.useHere();
  const cores = Origin.useCores();
  const now = Origin.useMinute();
  const showBackup = Access.useCreateGranted(core.BACKUP_RESOURCE_ID);
  if (!isPrototype || cores.length === 0) return null;
  const newest = here?.version;
  const shared = { now, showBackup, newest };
  // A Core with a yellow fact comes first.
  const rank = ({ state, version, disk, backup }: Origin.Core): number =>
    state === "disconnected" ||
    isVersionOld(version, newest) ||
    isDiskLow(disk, now) ||
    (showBackup && isBackupOld(backup, now))
      ? 0
      : 1;
  const others = [...cores].sort(
    (a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name),
  );
  return (
    <Page.Card title="Cores" flush>
      <div className={CSS.B("cores")}>
        <div>
          <List.Columns columns={showBackup ? [...COLUMNS, BACKUP_COLUMN] : COLUMNS}>
            <List.Headings />
            {here != null && <Item item={here} here {...shared} />}
            {others.map((item) => (
              <Item key={item.key} item={item} {...shared} />
            ))}
          </List.Columns>
        </div>
      </div>
    </Page.Card>
  );
};
