// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { validate } from "@synnaxlabs/site-common/util/validate";
import { deep } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";
import * as z from "zod";

import type { Invited } from "@/server/invitation";
import { Card } from "@/ui/auth/Card";
import { Fields, Submit } from "@/ui/auth/Fields";
import { OAuth } from "@/ui/auth/OAuth";
import { withTarget } from "@/ui/auth/redirect";
import { ReleaseNotes } from "@/ui/auth/ReleaseNotes";
import { useTwoStep } from "@/ui/auth/TwoStep";
import { useClerk } from "@/ui/clerk";
import { useAction } from "@/ui/useAction";

const path = deep.path<z.infer<typeof schema>>();

const schema = z.object({
  email: z.email("Enter your email address"),
  password: z.string().min(1, "Enter your password"),
});

export interface LoginProps {
  /** target is where to land after logging in. */
  target: string;
  /**
   * invited is the team invitation the visitor came to accept, or null for none. Its
   * address fills the email field and cannot change.
   */
  invited: Invited | null;
}

/** Login logs a user in with email and password, Google, or Microsoft. */
export const Login = ({ target, invited }: LoginProps): ReactElement => {
  const clerk = useClerk();
  const second = useTwoStep(target);
  const [oauthError, setOAuthError] = useState<string | null>(null);
  const methods = Form.use({
    values: { email: invited?.invitation.email ?? "", password: "" },
    schema,
  });

  const login = useAction(async () => {
    if (clerk?.client == null || !validate(methods)) return;
    const { email, password } = methods.value();
    const res = await clerk.client.signIn.create({ identifier: email, password });
    await second.proceed(clerk, res);
  });

  if (second.card != null) return second.card;

  return (
    <Card
      title="Log in"
      description={
        invited == null
          ? "Manage your Synnax licenses"
          : `Join ${invited.team.name} on Synnax`
      }
      error={login.error ?? oauthError}
      footer={
        <>
          <ReleaseNotes />
          <Text.Text level="small" color={9}>
            New to Synnax?{" "}
            <Text.Text
              el="a"
              level="small"
              variant="link"
              href={withTarget("/sign-up", target)}
            >
              Create an account
            </Text.Text>
          </Text.Text>
        </>
      }
    >
      <OAuth mode="login" target={target} onError={setOAuthError} />
      <Form.Form<typeof schema> {...methods}>
        <Fields onSubmit={login.run} disabled={clerk == null || login.loading}>
          <Form.TextField
            path={path.email}
            label="Email"
            required={false}
            padHelpText={false}
            inputProps={{
              type: "email",
              autoComplete: "username",
              autoFocus: invited == null,
              // Password managers skip a disabled field.
              readOnly: invited != null,
            }}
          />
          <Form.TextField
            path={path.password}
            label="Password"
            required={false}
            padHelpText={false}
            inputProps={{
              type: "password",
              autoComplete: "current-password",
              autoFocus: invited != null,
            }}
          />
          <Submit loading={login.loading} disabled={clerk == null}>
            Log in
            <Icon.Arrow.Right />
          </Submit>
          <Text.Text
            el="a"
            level="small"
            variant="link"
            href={withTarget("/login/reset", target)}
            className="portal-auth__reset"
          >
            Forgot your password?
          </Text.Text>
        </Fields>
      </Form.Form>
    </Card>
  );
};
