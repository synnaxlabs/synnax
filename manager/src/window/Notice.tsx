// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import type { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import type { PropsWithChildren, ReactElement } from "react";

import { CSS } from "@/css";
import { Card } from "@/window/Card";

export interface NoticeProps extends PropsWithChildren {
  icon: ReactElement;
  title: string;
  detail?: string;
  status?: Status.Variant;
}

/** A card that says one thing, with what to do about it at the end. */
export const Notice = ({
  icon,
  title,
  detail,
  status,
  children,
}: NoticeProps): ReactElement => (
  <Card>
    <Flex.Box x align="center" gap="large" className={CSS.BE("page", "notice")}>
      <Flex.Box y gap="tiny" grow className={CSS.BE("page", "notice-text")}>
        <Text.Text
          color={status == null ? 11 : undefined}
          status={status}
          weight={500}
          gap="medium"
        >
          {icon}
          {title}
        </Text.Text>
        {detail != null && (
          <Text.Text
            level="small"
            color={9}
            overflow="wrap"
            className={CSS.BE("page", "notice-detail")}
          >
            {detail}
          </Text.Text>
        )}
      </Flex.Box>
      <Flex.Box x gap="small" className={CSS.BE("page", "notice-actions")}>
        {children}
      </Flex.Box>
    </Flex.Box>
  </Card>
);
