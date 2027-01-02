// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import { Access } from "@synnaxlabs/pluto";
import { primitive, TimeSpan, type TimeStamp } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Fact } from "@/feature/cluster/Fact";
import { HERE, type Kept, type Member } from "@/feature/cluster/members";
import { CoreLink } from "@/platform/core-link";
import { CSS } from "@/platform/css";

const keptText = ({ interval, keep }: link.Backups): string => {
  let every = `Every ${interval.toString()}`;
  if (interval.equals(TimeSpan.DAY)) every = "Every day";
  else if (interval.equals(TimeSpan.HOUR)) every = "Every hour";
  return `${every}, the last ${keep}`;
};

const lastText = ({ status }: Kept, now: TimeStamp): string => {
  if (status == null) return "Not reported";
  const { last } = status.details;
  return last == null ? "None yet" : CoreLink.formatSince(last, now);
};

interface HereActionsProps {
  link: link.Link;
  /** The links of this Core. */
  links: link.Link[];
  kept?: Kept;
}

/** Counts the backups of a linked Core on this one. */
const useStored = (of: link.Link, kept?: Kept): number => {
  const { data = [] } = CoreLink.useBackups(kept?.status?.details.last);
  const cluster = of.status?.details.cluster;
  return data.filter(({ core }) => core === cluster).length;
};

/** Opens the dialog of the backups that this Core keeps. */
const Edit = ({ link: of, links, kept }: HereActionsProps): ReactElement | null => {
  const canEdit = Access.useUpdateGranted(link.resourceID(of.key));
  const open = CoreLink.useKeepBackupsModal();
  const stored = useStored(of, kept);
  if (!canEdit) return null;
  return (
    <Button.Button
      variant="outlined"
      size="small"
      onClick={() =>
        open({ link: of, stored, sharers: CoreLink.findSharers(links, of, true) })
      }
    >
      {kept == null ? "Keep backups" : "Edit"}
    </Button.Button>
  );
};

const ShowAll = ({ link: of }: Pick<HereActionsProps, "link">): ReactElement | null => {
  const stored = useStored(of);
  const open = CoreLink.useBackupsModal();
  const cluster = of.status?.details.cluster;
  if (stored === 0 || cluster == null) return null;
  return (
    <Button.Button
      variant="outlined"
      size="small"
      onClick={() => open({ of: { cluster, name: of.name } })}
    >
      {CoreLink.showBackupsLabel(stored)}
    </Button.Button>
  );
};

export interface BackupsProps {
  member: Member;
  /** The link of this Core to the member, or undefined for this Core itself. */
  link?: link.Link;
  /** The links of this Core. Two of them can lead to the member. */
  links: link.Link[];
  hereName: string;
  now: TimeStamp;
}

/** Says which Cores keep backups of a Core, and how they go. */
export const Backups = ({
  member: { kept },
  link: of,
  links,
  hereName,
  now,
}: BackupsProps): ReactElement | null => {
  const isKeptHere = kept.some(({ on }) => on.key === HERE);
  if (kept.length === 0 && of == null) return null;
  return (
    <Flex.Box
      y
      gap="medium"
      className={CSS.cls(
        CSS.BE("cluster-panel", "part"),
        CSS.BE("cluster-panel", "backups"),
      )}
    >
      <Text.Text level="small" color={9}>
        Backups
      </Text.Text>
      {of != null && !isKeptHere && (
        <Fact name={`On ${hereName}`} value="None">
          <Edit link={of} links={links} />
        </Fact>
      )}
      {kept.map((k) => {
        const { on, backups, status } = k;
        const by =
          on.key === HERE ? links.find(({ key }) => key === k.link) : undefined;
        return (
          <Flex.Box y key={`${on.key}/${k.link}`} gap="small">
            <Fact name={`On ${on.name}`} value={keptText(backups)}>
              {by != null && <Edit link={by} links={links} kept={k} />}
            </Fact>
            <Fact name="Last one" value={lastText(k, now)}>
              {by != null && <ShowAll link={by} />}
            </Fact>
            {status != null && status.variant !== "success" && (
              <Text.Text status={status.variant}>{status.message}</Text.Text>
            )}
            {primitive.isNonZero(status?.description) && (
              <Text.Text level="small" color={9}>
                {status?.description}
              </Text.Text>
            )}
          </Flex.Box>
        );
      })}
    </Flex.Box>
  );
};
