// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Logo } from "@synnaxlabs/lyra/logo";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { type ReactElement, useState } from "react";

import { Change } from "@/change";
import { Core } from "@/core";
import { CSS } from "@/css";
import { Native } from "@/native";
import { Groups } from "@/window/Group";
import { Hero } from "@/window/Hero";
import { Recordings } from "@/window/Recordings";

const ICONS: Record<Core.Question, ReactElement> = {
  stop: <Icon.Stop />,
  restart: <Icon.Refresh />,
  port: <Icon.Edit />,
};

const PORTS = { lower: 1, upper: 65536 };

interface AnswerProps {
  close: () => void;
}

const Port = ({ close }: AnswerProps): ReactElement => {
  const { state } = Native.useCore();
  const taken = state?.cause?.type === "port_in_use" ? state.cause.port : 0;
  const [port, setPort] = useState(Math.min(taken + 1, PORTS.upper - 1));
  return (
    <>
      <Input.Item label="New port" className={CSS.BE("window", "port")}>
        <Input.Numeric
          value={port}
          onChange={setPort}
          bounds={PORTS}
          integer
          showDragHandle={false}
          autoFocus
        />
      </Input.Item>
      <Flex.Box x gap="small" justify="center">
        <Button.Button onClick={close}>Cancel</Button.Button>
        <Change.Button
          change={{ type: "set_port", port }}
          onAsk={close}
          variant="filled"
          disabled={port === taken}
        >
          Use port {port}
        </Change.Button>
      </Flex.Box>
    </>
  );
};

export interface QuestionProps extends AnswerProps {
  question: Core.Question;
}

/** The question before a change. It takes over the window. */
export const Question = ({ question, close }: QuestionProps): ReactElement => {
  const core = Native.useCore();
  const { message, detail } = Core.describeQuestion(question, core);
  // The tasks that a person must start again come first, so a long list hides none.
  const activities = (core.state?.activities ?? []).toSorted(
    (a, b) =>
      Number(installation.staysStopped(b)) - Number(installation.staysStopped(a)),
  );
  const interrupts = question !== "port" && activities.length > 0;
  return (
    <div
      role="alertdialog"
      aria-label={message}
      className={CSS.BE("window", "question")}
      onKeyDown={(e) => {
        if (e.key === "Escape") close();
      }}
    >
      <Hero>
        <Logo.Mark
          className={CSS.cls(
            CSS.BE("window", "mark"),
            CSS.BEM("window", "mark", question),
          )}
        >
          {ICONS[question]}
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
        {question === "port" ? (
          <Port close={close} />
        ) : (
          <Flex.Box x gap="small" justify="center">
            <Button.Button onClick={close} autoFocus>
              Cancel
            </Button.Button>
            <Change.Button
              change={{ type: question }}
              onAsk={close}
              variant="filled"
              status={question === "stop" || interrupts ? "error" : undefined}
            >
              {question === "stop" ? "Stop" : "Restart"}
            </Change.Button>
          </Flex.Box>
        )}
      </Hero>
      {interrupts && (
        <Groups>
          <Recordings title="Recording now" activities={activities} markStaysStopped />
        </Groups>
      )}
    </div>
  );
};
