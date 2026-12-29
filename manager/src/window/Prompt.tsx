// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client/installation/internal";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Logo } from "@synnaxlabs/lyra/logo";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import type { PropsWithChildren, ReactElement } from "react";

import { Core } from "@/core";
import { CSS } from "@/css";
import { Native } from "@/native";
import { Cards } from "@/window/Card";
import { Hero } from "@/window/Hero";
import { Recordings } from "@/window/Recordings";

export interface PromptProps extends installation.Prompt, PropsWithChildren {
  icon: ReactElement;
  /** Colors the icon. Defaults to none. */
  variant?: "stop" | "update";
  /** What the change interrupts. */
  activities: installation.Activity[];
  /** Whether to mark each task that a person must start again. Defaults to true. */
  markStaysStopped?: boolean;
  /** Called when the person leaves the question with Escape. */
  onCancel: () => void;
}

/** A question that takes over the window, with its answers as the children. */
export const Prompt = ({
  icon,
  variant,
  message,
  detail,
  activities,
  markStaysStopped = true,
  onCancel,
  children,
}: PromptProps): ReactElement => {
  const diskFull = Core.isDiskFull(Native.useCore());
  return (
    <div
      role="alertdialog"
      aria-label={message}
      className={CSS.BE("window", "question")}
      onKeyDown={(e) => {
        if (e.key === "Escape") onCancel();
      }}
    >
      <Hero>
        <Logo.Mark
          className={CSS.cls(
            CSS.BE("window", "mark"),
            variant != null && CSS.BEM("window", "mark", variant),
          )}
        >
          {icon}
        </Logo.Mark>
        <Flex.Box y align="center" gap="medium">
          <Text.Text level="h5" weight={500} color={11}>
            {message}
          </Text.Text>
          <Status.Description
            level="small"
            color={9}
            overflow="wrap"
            className={CSS.BE("window", "detail")}
          >
            {detail}
          </Status.Description>
        </Flex.Box>
        <Flex.Box x gap="small" justify="center">
          {children}
        </Flex.Box>
      </Hero>
      {activities.length > 0 && (
        <Cards>
          <Recordings
            activities={activities}
            markStaysStopped={markStaysStopped}
            diskFull={diskFull}
          />
        </Cards>
      )}
    </div>
  );
};
