// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/saved-data/Dialog.css";

import { type ranger, status } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import type { TimeRange } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement, ReactNode } from "react";

import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { colored } from "@/platform/saved-data/marks";

const B = "saved-data-dialog";

/** The frame of a dialog that shows saved data over time. */
export const Frame = ({ className, ...rest }: Modal.FrameProps): ReactElement => (
  <Modal.Frame className={CSS.cls(CSS.B(B), className)} {...rest} />
);

export interface CardsProps {
  /** The card at the side, over the full height. */
  side: ReactNode;
  /** The fields over the timeline, in the same card. */
  fields?: ReactNode;
  timeline: ReactNode;
  outcome: ReactNode;
}

/** The three cards of the dialog: the side, the timeline, and the outcome. */
export const Cards = ({
  side,
  fields,
  timeline,
  outcome,
}: CardsProps): ReactElement => (
  <Modals.Cards className={CSS.BE(B, "cards")}>
    <div className={CSS.BE(B, "side")}>{side}</div>
    <Flex.Box y empty>
      {fields}
      <div className={CSS.BE(B, "timeline")}>{timeline}</div>
    </Flex.Box>
    {outcome}
  </Modals.Cards>
);

/** Takes the place of the timeline, such as to say that there is no data. */
export const Blank = ({ children }: PropsWithChildren): ReactElement => (
  <Flex.Box center full>
    {typeof children === "string" ? (
      <Text.Text color={9}>{children}</Text.Text>
    ) : (
      children
    )}
  </Flex.Box>
);

export interface FailureProps {
  /** What failed. Defaults to the read of the saved data. */
  message?: string;
  error: Error;
  /** Absent when only a reconnect reads again what failed. */
  retry?: () => void;
}

/** Says why something the dialog needs failed, and offers to try again. */
export const Failure = ({
  message = "Failed to read the saved data",
  error,
  retry,
}: FailureProps): ReactElement => (
  <Flex.Box x align="center" gap="huge">
    <Status.Summary
      variant="error"
      message={message}
      // The message of a failed query says only which query it was, not why it failed.
      description={status.fromException(error, message).description}
      center={false}
    />
    {retry != null && (
      <Button.Button variant="outlined" size="small" onClick={retry}>
        Try again
      </Button.Button>
    )}
  </Flex.Box>
);

/** The card under the timeline. Its children share the width. */
export const Outcome = ({ children }: PropsWithChildren): ReactElement => (
  <Flex.Box x align="stretch" className={CSS.BE(B, "outcome")}>
    {children}
  </Flex.Box>
);

export interface TotalProps extends PropsWithChildren {
  title: ReactNode;
}

/** The large text of an outcome, with lines under it. */
export const Total = ({ title, children }: TotalProps): ReactElement => (
  <Flex.Box y gap="medium" className={CSS.BE(B, "total")}>
    <Text.Text level="h2" weight={500}>
      {title}
    </Text.Text>
    {children}
  </Flex.Box>
);

/** One range in the list of {@link RangeLosses}. */
export interface RangeLine {
  key: ranger.Key;
  name: string;
  /** Absent until the range loads. */
  timeRange?: TimeRange;
  /** The color of the range on the timeline. Null for no swatch. */
  color?: string | null;
  /** The size of the data that goes. Absent when the range keeps its data. */
  loss?: string;
}

const LINE_HEIGHT = 24;

export interface RangeLossesProps extends PropsWithChildren {
  /** Absent when no range loses data. The children then say so. */
  heading?: ReactNode;
  lines: RangeLine[];
  /** The range under the pointer, here or on the timeline. */
  hovered?: ranger.Key;
  onHover: (key?: ranger.Key) => void;
}

/** The ranges that lose data, with the children after the last one. */
export const RangeLosses = ({
  heading,
  lines,
  hovered,
  onHover,
  children,
}: RangeLossesProps): ReactElement => (
  <Flex.Box y gap="medium" className={CSS.BE(B, "losses")}>
    {heading == null ? (
      <Text.Text color={9}>{children}</Text.Text>
    ) : (
      <>
        <Flex.Box x align="center" justify="between" className={CSS.BE(B, "heading")}>
          {heading}
        </Flex.Box>
        <List.Frame<ranger.Key>
          data={lines.map(({ key }) => key)}
          itemHeight={LINE_HEIGHT}
          virtual
        >
          <List.Scroll
            className={CSS.BE(B, "ranges")}
            onPointerLeave={() => onHover(undefined)}
          >
            <List.Items<ranger.Key>>
              {({ key, index, translate }) => (
                <Line
                  key={key}
                  line={lines[index]}
                  top={translate}
                  hovered={key === hovered}
                  onHover={onHover}
                />
              )}
            </List.Items>
            {children}
          </List.Scroll>
        </List.Frame>
      </>
    )}
  </Flex.Box>
);

interface LineProps extends Pick<RangeLossesProps, "onHover"> {
  line: RangeLine;
  /** How far down the list it is, in pixels. */
  top?: number;
  hovered: boolean;
}

const Line = ({
  line: { key, name, timeRange, color, loss },
  top,
  hovered,
  onHover,
}: LineProps): ReactElement => (
  <Flex.Box
    x
    align="center"
    className={CSS.cls(CSS.BE(B, "range"), hovered && CSS.BEM(B, "range", "hovered"))}
    style={{ top }}
    onPointerEnter={() => onHover(key)}
  >
    {color !== null && <span className={CSS.BE(B, "swatch")} style={colored(color)} />}
    <Text.Text overflow="fade" className={CSS.BE(B, "name")}>
      {name}
    </Text.Text>
    {timeRange != null && (
      <div className={CSS.BE(B, "span")}>
        <Telem.Text.TimeRange level="small">{timeRange}</Telem.Text.TimeRange>
      </div>
    )}
    <div className={CSS.BE(B, "size")}>
      <Text.Text level="small" color={loss == null ? 9 : 11}>
        {loss ?? "Kept"}
      </Text.Text>
    </div>
  </Flex.Box>
);
