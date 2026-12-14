// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/status/Notification.css";

import { array, primitive } from "@synnaxlabs/x";
import {
  type ComponentPropsWithRef,
  isValidElement,
  type ReactElement,
  useState,
} from "react";

import { Button } from "@/button";
import { CSS } from "@/css";
import { Flex } from "@/flex";
import { Icon } from "@/icon";
import { type NotificationSpec, toString } from "@/status/core";
import { renderDescription } from "@/status/description";
import { Indicator } from "@/status/Indicator";
import { Text as TelemText } from "@/telem/text";
import { Text } from "@/text";

interface ActionProps {
  action: ReactElement | Button.ButtonProps;
}

const Action = ({ action }: ActionProps): ReactElement => {
  if (isValidElement(action)) return action;
  const { key: _, ...props } = action;
  return <Button.Button {...props} size="tiny" />;
};

export interface NotificationProps extends ComponentPropsWithRef<"div"> {
  status: NotificationSpec;
  silence: (key: string) => void;
  actions?: ReactElement | Button.ButtonProps[];
  /** Custom indicator glyph, tinted with the status variant color. */
  icon?: ReactElement<Icon.IconProps>;
}

export const Notification = ({
  status: stat,
  silence,
  actions,
  icon,
  className,
  children,
  onAnimationEnd,
  ...rest
}: NotificationProps): ReactElement => {
  const { key, time, count, message, description, variant, name } = stat;
  const getCopyText = () => toString(stat);
  // The entrance plays once per arrival. A parent that hides and shows the card, as a
  // popover does to move up the top layer, would replay a plain CSS animation.
  const [entered, setEntered] = useState<string | null>(null);
  const timeKey = time.toString();

  return (
    // The key remounts the card when a repeat arrives, replaying the entrance
    // animation.
    <div
      className={CSS.cls(
        CSS.B("notification"),
        entered !== timeKey && CSS.M("entering"),
        className,
      )}
      key={timeKey}
      onAnimationEnd={(e) => {
        if (e.target === e.currentTarget) setEntered(timeKey);
        onAnimationEnd?.(e);
      }}
      role="status"
      {...rest}
    >
      <Indicator variant={variant} className={CSS.BE("notification", "indicator")}>
        {icon}
      </Indicator>
      <div className={CSS.BE("notification", "text")}>
        <div className={CSS.BE("notification", "chrome")}>
          <Flex.Box
            x
            align="center"
            gap="small"
            className={CSS.BE("notification", "stamp")}
          >
            {count > 1 && <Text.Text level="tiny" color={9}>{`x${count}`}</Text.Text>}
            <TelemText.TimeStamp level="tiny" color={9} format="time">
              {time}
            </TelemText.TimeStamp>
          </Flex.Box>
          <Flex.Box x gap="tiny" className={CSS.BE("notification", "controls")}>
            <Button.Copy
              text={getCopyText}
              variant="text"
              size="small"
              tooltip="Copy diagnostics"
              square
              textColor={10}
            />
            <Button.Button
              variant="outlined"
              size="small"
              tooltip="Silence"
              onClick={() => silence(key)}
            >
              <Icon.Close />
            </Button.Button>
          </Flex.Box>
        </div>
        {primitive.isNonZero(name) && (
          <Text.Text
            level="small"
            status={variant}
            weight={500}
            overflow="fade"
            className={CSS.BE("notification", "name")}
          >
            {name}
          </Text.Text>
        )}
        {children ?? (
          <Text.Text className={CSS.BE("notification", "message")}>{message}</Text.Text>
        )}
        {primitive.isNonZero(description) && (
          <Text.Text
            level="small"
            color={9}
            lineClamp={8}
            className={CSS.BE("notification", "description")}
          >
            {renderDescription(description)}
          </Text.Text>
        )}
      </div>
      {actions != null && (
        <Flex.Box
          x
          align="center"
          justify="end"
          className={CSS.BE("notification", "actions")}
        >
          {array.toArray<ReactElement | Button.ButtonProps>(actions).map((a) => (
            <Action key={a.key} action={a} />
          ))}
        </Flex.Box>
      )}
    </div>
  );
};
