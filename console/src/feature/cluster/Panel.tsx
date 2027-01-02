// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/cluster/Panel.css";

import { type metrics, replication } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import { Access } from "@synnaxlabs/pluto";
import { primitive, Size, type TimeStamp } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement } from "react";

import { percentText, sharesOf } from "@/feature/cluster/load";
import {
  type Cluster,
  isBroken,
  type Member,
  type Pair,
} from "@/feature/cluster/members";
import type { Target } from "@/feature/cluster/Picture";
import { Replication } from "@/feature/cluster/replication";
import { delayText } from "@/feature/cluster/step";
import { CoreLink } from "@/platform/core-link";
import { CSS } from "@/platform/css";
import { Version } from "@/platform/version";

const B = "cluster-panel";

interface FactProps {
  name: string;
  value: string;
  /** Numeric for a value that changes in place. */
  variant?: Text.Variant;
}

const Fact = ({ name, value, variant }: FactProps): ReactElement => (
  <Flex.Box x justify="between" gap="large">
    <Text.Text color={9}>{name}</Text.Text>
    <Text.Text variant={variant} overflow="fade">
      {value}
    </Text.Text>
  </Flex.Box>
);

interface LoadFactsProps {
  load: metrics.Load;
}

const LoadFacts = ({ load }: LoadFactsProps): ReactElement => {
  const { disk } = load;
  const { memory, cpu } = sharesOf(load);
  // The Core keeps its samples in memory, or it cannot read the size of its disk.
  let space = "Not reported";
  if (disk != null) {
    const used = Size.bytes(disk.size.valueOf() - disk.free.valueOf());
    space = `${used.toString("semantic")} of ${disk.size.toString("semantic")}`;
  }
  return (
    <Flex.Box y gap="medium" className={CSS.BE(B, "part")}>
      <Fact
        name="Recording"
        value={`${load.recording.toString("semantic")}/s`}
        variant="numeric"
      />
      <Fact name="Disk" value={space} variant="numeric" />
      <Fact name="Memory" value={percentText(memory?.now ?? 0)} variant="numeric" />
      <Fact name="CPU" value={percentText(cpu?.now ?? 0)} variant="numeric" />
    </Flex.Box>
  );
};

interface FrameProps extends PropsWithChildren {
  title: string;
  state: string;
  isBroken: boolean;
  description?: string;
  onClose: () => void;
}

const Frame = ({
  title,
  state,
  isBroken,
  description,
  onClose,
  children,
}: FrameProps): ReactElement => (
  <Flex.Box y el="aside" empty aria-label={title} className={CSS.B(B)}>
    <Flex.Box x align="center" className={CSS.BE(B, "header")}>
      <Text.Text weight={500} overflow="fade">
        {title}
      </Text.Text>
      <Text.Text
        level="small"
        color={9}
        status={isBroken ? "error" : undefined}
        overflow="nowrap"
        className={CSS.BE(B, "state")}
      >
        {state}
      </Text.Text>
      <Button.Button
        variant="text"
        size="small"
        aria-label="Close"
        tooltip={
          <Text.Text level="small" gap="small">
            Close
            <Shortcut.Text binding={Shortcut.parse("Escape")} level="small" />
          </Text.Text>
        }
        onClick={onClose}
      >
        <Icon.Close />
      </Button.Button>
    </Flex.Box>
    <Flex.Box y empty className={CSS.BE(B, "body")}>
      {primitive.isNonZero(description) && (
        <div className={CSS.BE(B, "part")}>
          <Text.Text>{description}</Text.Text>
        </div>
      )}
      {children}
    </Flex.Box>
  </Flex.Box>
);

interface CorePanelProps extends Omit<PanelProps, "chosen"> {
  member: Member;
}

const CorePanel = ({
  member,
  cluster: { members, pairs },
  now,
  onChoose,
  onLit,
}: CorePanelProps): ReactElement => {
  const {
    key,
    name,
    state,
    message,
    description,
    since,
    version,
    address,
    failed,
    load,
  } = member;
  const isUp = state === "connected";
  const names = new Map(members.map(({ key, name }) => [key, name]));
  const links = pairs.filter(({ ends }) => ends.includes(key));
  return (
    <Frame
      title={name}
      state={
        since == null ? message : `${message} since ${CoreLink.formatSince(since, now)}`
      }
      isBroken={isBroken(state)}
      description={isUp ? undefined : description}
      onClose={() => onChoose(null)}
    >
      {failed.map(({ key, name, message, description }) => (
        <Flex.Box y key={key} gap="tiny" className={CSS.BE(B, "part")}>
          <Text.Text status="error">{`${name}: ${message}`}</Text.Text>
          {primitive.isNonZero(description) && (
            <Text.Text level="small" color={9}>
              {description}
            </Text.Text>
          )}
        </Flex.Box>
      ))}
      {load != null && <LoadFacts load={load} />}
      {(primitive.isNonZero(version) || primitive.isNonZero(address)) && (
        <Flex.Box y gap="medium" className={CSS.BE(B, "part")}>
          {primitive.isNonZero(version) && (
            <Fact name="Release" value={Version.format(version)} />
          )}
          {primitive.isNonZero(address) && <Fact name="Address" value={address} />}
        </Flex.Box>
      )}
      {links.length > 0 && (
        <Flex.Box
          y
          gap="tiny"
          className={CSS.cls(CSS.BE(B, "part"), CSS.BE(B, "links"))}
        >
          <Text.Text level="small" color={9}>
            Links
          </Text.Text>
          {links.map((pair) => (
            <Button.Button
              key={pair.key}
              variant="text"
              className={CSS.BE(B, "link")}
              onClick={() => {
                onLit(null);
                onChoose({ type: "link", key: pair.key });
              }}
              onPointerEnter={() => onLit(pair.key)}
              onPointerLeave={() => onLit(null)}
            >
              <Icon.Link />
              <Text.Text overflow="fade" className={CSS.BE(B, "link-name")}>
                {names.get(pair.ends.find((end) => end !== key) ?? key)}
              </Text.Text>
              <Text.Text
                color={9}
                status={isBroken(pair.state) ? "error" : undefined}
                overflow="nowrap"
              >
                {pair.message}
              </Text.Text>
            </Button.Button>
          ))}
        </Flex.Box>
      )}
    </Frame>
  );
};

interface CopiesProps {
  ends: Member[];
}

/** Opens the dialog of a policy for each of the two ways over a link. */
const Copies = ({ ends }: CopiesProps): ReactElement | null => {
  const canCreate = Access.useCreateGranted(replication.policy.TYPE_RESOURCE_ID);
  const openDialog = Replication.usePolicyDialog();
  const [a, b] = ends;
  if (
    !canCreate ||
    ends.some(({ cluster, state }) => !cluster || state !== "connected")
  )
    return null;
  return (
    <Flex.Box y gap="tiny" className={CSS.cls(CSS.BE(B, "part"), CSS.BE(B, "links"))}>
      <Text.Text level="small" color={9}>
        Create policy
      </Text.Text>
      {[
        { from: a, to: b },
        { from: b, to: a },
      ].map(({ from, to }) => (
        <Button.Button
          key={to.key}
          variant="text"
          className={CSS.BE(B, "link")}
          onClick={() => openDialog({ from: [from.cluster ?? ""], to: to.cluster })}
        >
          <Icon.Sync />
          <Text.Text overflow="fade" className={CSS.BE(B, "link-name")}>
            {`Copy ${from.name} to ${to.name}`}
          </Text.Text>
        </Button.Button>
      ))}
    </Flex.Box>
  );
};

interface LinkPanelProps extends Pick<PanelProps, "cluster" | "onChoose"> {
  pair: Pair;
}

const LinkPanel = ({
  pair: { ends, state, message, description, delay },
  cluster: { members },
  onChoose,
}: LinkPanelProps): ReactElement => {
  const both = ends.flatMap((end) => members.find(({ key }) => key === end) ?? []);
  return (
    <Frame
      title={both.map(({ name }) => name).join(" to ")}
      state={message}
      isBroken={isBroken(state)}
      description={description}
      onClose={() => onChoose(null)}
    >
      {delay != null && (
        <div className={CSS.BE(B, "part")}>
          <Fact name="Delay" value={delayText(delay)} variant="numeric" />
        </div>
      )}
      {both.length === 2 && state === "connected" && <Copies ends={both} />}
    </Frame>
  );
};

export interface PanelProps {
  cluster: Cluster;
  now: TimeStamp;
  chosen: Target;
  onChoose: (target: Target | null) => void;
  /** Called with the key of the link that the pointer is on, or null. */
  onLit: (key: string | null) => void;
}

/** Shows the facts of one Core or one link, or nothing once it is gone. */
export const Panel = ({ chosen, ...rest }: PanelProps): ReactElement | null => {
  const { members, pairs } = rest.cluster;
  const { type, key } = chosen;
  const member = type === "core" ? members.find((m) => m.key === key) : undefined;
  if (member != null) return <CorePanel member={member} {...rest} />;
  const pair = type === "link" ? pairs.find((p) => p.key === key) : undefined;
  return pair == null ? null : <LinkPanel pair={pair} {...rest} />;
};
