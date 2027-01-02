// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/overview/Overview.css";

import { channel, framer } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access, Channel, Panel as PlutoPanel, Readout } from "@synnaxlabs/pluto";
import type { ReactElement, ReactNode } from "react";

import { CalculationSection } from "@/feature/channel/overview/Calculation";
import { ContextMenu } from "@/feature/channel/overview/ContextMenu";
import { Details } from "@/feature/channel/overview/Details";
import { Header } from "@/feature/channel/overview/Header";
import { Records } from "@/feature/channel/overview/Source";
import { useSplitUses } from "@/feature/channel/overview/useSplitUses";
import { Saved } from "@/feature/channel/saved";
import { ChannelView } from "@/platform/channel-view";
import { CSS } from "@/platform/css";
import { Device } from "@/platform/device";
import type { Panel } from "@/platform/panel";
import { RecordPage } from "@/platform/record-page";
import { UsedBy } from "@/platform/used-by";
import { Vis } from "@/platform/vis";

interface ChannelProps {
  ch: channel.Channel;
}

/** The newest value and the last minutes of data, for a user who can read them. */
const Newest = ({ ch }: ChannelProps): ReactElement | null => {
  const canRead = Access.useRetrieveGranted(framer.resourceID(String(ch.key)));
  if (!canRead || ChannelView.of(ch.payload) !== "plot") return null;
  return (
    <div className={CSS.BE("channel-overview", "newest")}>
      <Vis.InlineCanvas>
        <Readout.Preview channel={ch.key} />
      </Vis.InlineCanvas>
    </div>
  );
};

/** Drops the direction, so uses that all read show with no heading of their own. */
const withoutDirection = ({ id }: UsedBy.Use): UsedBy.Use => ({ id });

interface UsesProps extends ChannelProps {
  /** Shows between what feeds the channel and what uses it. */
  children: ReactNode;
}

const Uses = ({ ch, children }: UsesProps): ReactElement => {
  const uses = useSplitUses(ch.key);
  const { sources = [], outputs = [], rest = [] } = uses ?? {};
  const written = rest.some(({ direction }) => direction === "write");
  // The calculation has a section of its own, with its expression.
  const records = sources.filter(({ id }) => id.type !== "calculation");
  const actions = <Device.ChangeSourceButton keys={[ch.key]} />;
  return (
    <>
      <CalculationSection ch={ch} />
      {records.length > 0 && (
        <Records
          title="Source"
          icon={<Icon.Device />}
          actions={actions}
          records={records}
        />
      )}
      {outputs.length > 0 && (
        <Records
          title="Output"
          icon={<Icon.Device />}
          actions={actions}
          records={outputs}
        />
      )}
      {children}
      {uses != null && (
        <RecordPage.Section title="Used by" icon={<Icon.UsedBy />}>
          <div
            className={CSS.cls(
              CSS.BE("channel-overview", "uses"),
              // A target with no key, so a right click opens no channel menu here.
              rest.length > 0 && Menu.CONTEXT_TARGET,
            )}
          >
            <UsedBy.List
              kind="channel"
              uses={written ? rest : rest.map(withoutDirection)}
            />
          </div>
        </RecordPage.Section>
      )}
    </>
  );
};

const Body = ({ channelKey }: { channelKey: channel.Key }): ReactElement => {
  const ch = Channel.use({ key: channelKey });
  const canUpdate = Access.useUpdateGranted(channel.resourceID(channelKey));
  const canEdit = canUpdate && !ch.builtin;
  return (
    <RecordPage.Page
      itemKey={String(channelKey)}
      menu={({ keys }) => <ContextMenu keys={keys.map(Number)} />}
    >
      <Header ch={ch} canEdit={canEdit} />
      <Newest ch={ch} />
      <Uses ch={ch}>
        <Details ch={ch} canEdit={canEdit} />
        <Saved.Section ch={ch} />
      </Uses>
    </RecordPage.Page>
  );
};

export const Overview: Panel.Content = () => {
  const { key } = PlutoPanel.useTabResource();
  // A tab can swap its channel in place, so the key drops the state of the last one.
  return <Body key={key} channelKey={Number(key)} />;
};
