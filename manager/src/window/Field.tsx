// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import type { PropsWithChildren, ReactElement } from "react";

import type { Core } from "@/core";
import { CSS } from "@/css";
import { Card } from "@/window/Card";

/** What each part of the settings form gets. */
export interface FormProps {
  /** The settings that the Core uses. */
  used: Core.Settings;
  /** The settings that the page shows. */
  value: Core.Settings;
  onChange: (changes: Core.Settings) => void;
}

export interface NoteProps {
  /** Colors the text. Defaults to none. */
  status?: "warning" | "error";
  children?: string;
}

/** What a person should know about a value that they chose. */
export const Note = ({ status, children }: NoteProps): ReactElement | null =>
  children == null ? null : (
    <Text.Text
      level="small"
      color={status == null ? 9 : undefined}
      status={status}
      overflow="wrap"
      className={CSS.BE("settings", "note")}
    >
      {children}
    </Text.Text>
  );

export interface FieldProps extends PropsWithChildren {
  label: string;
  /** What the setting does, under its label. */
  description: string;
  /** The {@link Note} under the setting. */
  note?: ReactElement;
}

/** A setting: its name and what it does, with its control at the end. */
export const Field = ({
  label,
  description,
  note,
  children,
}: FieldProps): ReactElement => (
  <div className={CSS.BE("settings", "field")}>
    <div className={CSS.BE("settings", "text")}>
      <Text.Text color={10}>{label}</Text.Text>
      <Text.Text level="small" color={9} overflow="fade">
        {description}
      </Text.Text>
    </div>
    {children}
    {note}
  </div>
);

export interface SectionProps extends PropsWithChildren {
  title: string;
}

/** Settings that belong together, in a card under their title. */
export const Section = ({ title, children }: SectionProps): ReactElement => (
  <Flex.Box y gap="small" className={CSS.BE("settings", "section")}>
    <Text.Text level="small" weight={500} color={9}>
      {title}
    </Text.Text>
    <Card>{children}</Card>
  </Flex.Box>
);
