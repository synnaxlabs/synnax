// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { user } from "@synnaxlabs/client";
import { Avatar as Base } from "@synnaxlabs/lyra/avatar";
import type { ReactElement } from "react";

import { useAvatarImage } from "@/user/queries";

export interface AvatarProps extends Omit<Base.AvatarProps, "name" | "image"> {
  user: Pick<user.User, "key" | "name">;
}

/**
 * The picture of a user. Shows their initials when they have none, while it loads, and
 * when the caller may not see it. Follows a change that anyone makes.
 */
export const Avatar = ({ user: { key, name }, ...rest }: AvatarProps): ReactElement => {
  const { data: image } = useAvatarImage({ key });
  return <Base.Avatar name={name} image={image ?? undefined} {...rest} />;
};
