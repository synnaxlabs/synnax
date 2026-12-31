// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";

import type { SparkplugTagID } from "@/feature/mqtt/task/types";

export interface SparkplugNodeFieldsProps {
  path: deep.Target<Pick<SparkplugTagID, "group" | "edgeNode">>;
  /** Group takes focus when the fields mount. */
  autoFocus?: boolean;
}

export const SparkplugNodeFields = ({
  path,
  autoFocus = false,
}: SparkplugNodeFieldsProps) => {
  const node = deep.widen(path);
  return (
    <Flex.Box x>
      <Form.TextField
        path={node.group}
        label="Group"
        inputProps={autoFocus ? FOCUSED_GROUP_INPUT_PROPS : undefined}
        grow
      />
      <Form.TextField path={node.edgeNode} label="Edge node" grow />
    </Flex.Box>
  );
};

export interface SparkplugTagFieldsProps {
  path: deep.Target<SparkplugTagID>;
}

export const SparkplugTagFields = ({ path }: SparkplugTagFieldsProps) => {
  const tag = deep.widen(path);
  // A tag added by name has no group yet, so its fields open on the group.
  const group = Form.useFieldValue(tag.group);
  return (
    <>
      <SparkplugNodeFields path={path} autoFocus={group === ""} />
      <Flex.Box x>
        <Form.TextField
          path={tag.device}
          label="Device"
          inputProps={DEVICE_INPUT_PROPS}
          grow
        />
        <Form.TextField path={tag.tag} label="Tag" grow />
      </Flex.Box>
    </>
  );
};

const FOCUSED_GROUP_INPUT_PROPS = { autoFocus: true } as const;

const DEVICE_INPUT_PROPS = { placeholder: "None" } as const;
