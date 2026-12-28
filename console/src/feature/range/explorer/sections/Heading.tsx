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
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import type { CSSProperties, ReactElement } from "react";

import type { Section } from "@/feature/range/explorer/sections/sections";
import { CSS } from "@/platform/css";
import { Origin } from "@/platform/origin";
import { Version } from "@/platform/version";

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
  const now = Origin.useMinute();
  const [last] = ranges;
  return (
    <div className={CSS.B(B)} style={place(translate)}>
      <Header.Group
        size="large"
        open={open}
        onOpenChange={(next) => onOpenChange(key, next)}
      >
        <Status.Indicator variant={Origin.variantOf(core)} />
        <span className={CSS.BE(B, "name")}>{name}</span>
        <span className={CSS.BE(B, "state")}>
          <Origin.State core={core} />
        </span>
        {core.state !== "connected" && core.version != null && (
          <Fact name="Version" value={Version.format(core.version)} />
        )}
        <Fact
          name="Last range"
          value={
            last == null
              ? "-"
              : Origin.formatWhen(last.timeRange.makeValid().start, now)
          }
        />
        <Fact name="Newest value" value={Origin.formatNewest(core.newest, now)} />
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
