// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Note } from "@synnaxlabs/lyra/note";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { type DragEvent, type ReactElement } from "react";

import { Connection } from "@/platform/connection";
import { CSS } from "@/platform/css";
import { Session } from "@/session";

/** Says that the link to the Core is lost, and how old the values on screen are. */
export const LostLink = (): ReactElement | null => {
  const key = Session.Linked.useKey();
  const { lostAt } = Session.Linked.useLink(key);
  if (lostAt == null) return null;
  const name = Session.Linked.nameOf(key);
  return (
    <Note.Note variant="warning" x className={CSS.B("lost-link")}>
      <Text.Text weight={500} color={11}>
        <Icon.Disconnect />
        The link to {name} is lost
      </Text.Text>
      <Text.Text color={9} overflow="fade">
        {`Values are from ${lostAt.toString("time", "local")} or before. Commands do not reach ${name}.`}
      </Text.Text>
      <Connection.Retry variant="outlined" size="small" />
    </Note.Note>
  );
};

const plural = (count: number, word: string): string =>
  count === 1 ? `This ${word}` : `These ${word}s`;

const reasonOf = (items: Haul.Item[], from: string, to: string): string => {
  const channels = items.filter(({ type }) => type === "channel").length;
  if (channels > 0)
    return `${plural(channels, "channel")} ${channels === 1 ? "is" : "are"} on ${from}. A panel of ${to} can only use channels of ${to}.`;
  return `This is on ${from}. A panel of ${to} can only show what is on ${to}.`;
};

/** Covers the panels of a Core while a person drags something from another Core. */
export const ForeignDrag = (): ReactElement | null => {
  const key = Session.Linked.useKey();
  const drag = Haul.useForeignDrag();
  const controls = Haul.useContext();
  const addStatus = Status.useAdder();
  if (drag?.scope == null) return null;
  const name = Session.Linked.nameOf(key);
  const description = reasonOf(drag.items, Session.Linked.nameOf(drag.scope), name);
  const message = `Cannot drop on ${name}`;
  const handleDragOver = (e: DragEvent) => {
    e.preventDefault();
    e.stopPropagation();
  };
  const handleDrop = (e: DragEvent) => {
    handleDragOver(e);
    addStatus({ variant: "warning", message, description });
    // No target takes the drop, so nothing else ends the drag.
    controls?.end({ x: e.screenX, y: e.screenY });
  };
  return (
    <Flex.Box
      center
      className={CSS.B("foreign-drag")}
      onDragOver={handleDragOver}
      onDrop={handleDrop}
    >
      <Status.Summary variant="warning" message={message} description={description} />
    </Flex.Box>
  );
};
