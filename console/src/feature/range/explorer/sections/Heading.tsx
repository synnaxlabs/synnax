// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/range/explorer/sections/Sections.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Header } from "@synnaxlabs/lyra/header";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { TimeSpan } from "@synnaxlabs/x";
import type { CSSProperties, ReactElement } from "react";

import type { Section } from "@/feature/range/explorer/sections/sections";
import { formatNewest, formatWhen } from "@/feature/range/explorer/sections/when";
import { CSS } from "@/platform/css";
import type { Origin } from "@/platform/origin";

const B = "range-section";

export interface HeadingProps {
  section: Section;
  /** Where the heading sits in the list, in pixels. */
  translate?: number;
  onOpenChange: (key: string, open: boolean) => void;
}

const place = (translate: number = 0): CSSProperties => ({ top: translate });

/** The heading of a day. */
export const DayHeading = ({
  section: { key, name, ranges, open },
  translate,
  onOpenChange,
}: HeadingProps): ReactElement => (
  <div className={CSS.B(B)} style={place(translate)}>
    <Header.Group
      size="large"
      open={open}
      onOpenChange={(next) => onOpenChange(key, next)}
    >
      {name}
      <Text.Text level="tiny" color={9}>
        {ranges.length} {ranges.length === 1 ? "range" : "ranges"}
      </Text.Text>
    </Header.Group>
  </div>
);

const STATE_TEXT: Record<Origin.LinkState, string> = {
  connected: "Connected",
  disconnected: "Not connected",
  shut_down: "Shut down",
};

export const useMinute = () => useNow((now) => now.add(TimeSpan.seconds(5)));

export const variantOf = ({ problem, state }: Origin.Core): Status.Variant =>
  problem?.variant ?? (state === "shut_down" ? "disabled" : "success");

interface StateProps {
  core: Origin.Core;
  /** Says nothing about a Core that is on and has no problem. */
  quiet?: boolean;
}

/** The worst problem of a Core and its start, or its state when it has none. */
export const State = ({ core, quiet = false }: StateProps): ReactElement | null => {
  const now = useMinute();
  const { problem, state, since } = core;
  if (problem != null)
    return (
      <Text.Text level="small" status={problem.variant} overflow="fade">
        {problem.text} since {formatWhen(problem.since, now)}
      </Text.Text>
    );
  if (state === "connected" && quiet) return null;
  return (
    <Text.Text level="small" color={9} overflow="fade">
      {STATE_TEXT[state]}
      {state === "shut_down" && ` since ${formatWhen(since, now)}`}
    </Text.Text>
  );
};

interface FactProps {
  name: string;
  value: string;
}

const Fact = ({ name, value }: FactProps): ReactElement => (
  <Text.Text level="small" color={9} className={CSS.BE(B, "fact")} gap="small">
    <span className={CSS.BE(B, "fact-name")}>{name}</span>
    {value}
  </Text.Text>
);

export interface CoreHeadingProps extends HeadingProps {
  core: Origin.Core;
}

/** One line for a Core: its state or worst problem, last range, and newest value. */
export const CoreHeading = ({
  core,
  section: { key, name, ranges, open },
  translate,
  onOpenChange,
}: CoreHeadingProps): ReactElement => {
  const now = useMinute();
  const [last] = ranges;
  return (
    <div className={CSS.B(B)} style={place(translate)}>
      <Header.Group
        size="large"
        open={open}
        onOpenChange={(next) => onOpenChange(key, next)}
      >
        <Status.Indicator variant={variantOf(core)} />
        <span className={CSS.BE(B, "name")}>{name}</span>
        <span className={CSS.BE(B, "state")}>
          <State core={core} />
        </span>
        <Fact
          name="Last range"
          value={last == null ? "-" : formatWhen(last.timeRange.makeValid().start, now)}
        />
        <Fact name="Newest value" value={formatNewest(core.newest, now)} />
      </Header.Group>
    </div>
  );
};

export interface MoreProps {
  section: Section;
  translate?: number;
  onClick: () => void;
}

/** Shows the older ranges of a Core. */
export const More = ({ section, translate, onClick }: MoreProps): ReactElement => (
  <div className={CSS.B(B)} style={place(translate)}>
    <Button.Button
      variant="text"
      size="small"
      textColor={9}
      className={CSS.BE(B, "more")}
      onClick={onClick}
    >
      Show all {section.ranges.length}
    </Button.Button>
  </div>
);
