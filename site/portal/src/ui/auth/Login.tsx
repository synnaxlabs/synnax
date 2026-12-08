// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { deep } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";
import * as z from "zod";

import type { Invited } from "@/server/invitation";
import { Card } from "@/ui/auth/Card";
import { Fields } from "@/ui/auth/Fields";
import { OAuth } from "@/ui/auth/OAuth";
import { withTarget } from "@/ui/auth/redirect";
import { ReleaseNotes } from "@/ui/auth/ReleaseNotes";
import { secondFactor } from "@/ui/auth/secondFactor";
import { start } from "@/ui/auth/session";
import { type Clerk, useClerk } from "@/ui/clerk";
import { useAction } from "@/ui/useAction";

const path = deep.path<z.infer<typeof schema>>();

const codePath = deep.path<z.infer<typeof codeSchema>>();

const schema = z.object({
  email: z.email("Enter your email address"),
  password: z.string().min(1, "Enter your password"),
});

const codeSchema = z.object({ code: z.string().trim().min(1, "Enter the code") });

type SignIn = NonNullable<Clerk["client"]>["signIn"];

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
  // factor is the second step Clerk asked for, or null while on the password step.
  const [factor, setFactor] = useState<secondFactor.CodeFactor | null>(null);
  const [backup, setBackup] = useState<secondFactor.CodeFactor | null>(null);
  const [oauthError, setOAuthError] = useState<string | null>(null);
  const methods = Form.use({
    values: { email: invited?.invitation.email ?? "", password: "" },
    schema,
  });
  const codeMethods = Form.use({ values: { code: "" }, schema: codeSchema });

  // proceed finishes a sign-in, or moves to the second step Clerk asks for.
  const proceed = async (loaded: Clerk, res: SignIn): Promise<void> => {
    if (res.status === "complete")
      return await start(loaded, res.createdSessionId, target);
    if (res.status === "needs_second_factor" || res.status === "needs_client_trust") {
      const next = secondFactor.choose(res.supportedSecondFactors);
      if (next == null)
        throw new Error("This account needs a step the portal cannot do");
      await secondFactor.prepare(res, next);
      setFactor(next);
      setBackup(secondFactor.backupCode(res.supportedSecondFactors));
      return;
    }
    throw new Error(`Login needs ${res.status ?? "another step"}`);
  };

  const login = useAction(async () => {
    if (clerk?.client == null || !methods.validate()) return;
    const { email, password } = methods.value();
    const res = await clerk.client.signIn.create({ identifier: email, password });
    await proceed(clerk, res);
  });

  const verify = useAction(async () => {
    if (clerk?.client == null || factor == null || !codeMethods.validate()) return;
    const res = await clerk.client.signIn.attemptSecondFactor({
      strategy: factor.strategy,
      code: codeMethods.value().code,
    });
    if (res.status === "complete")
      return await start(clerk, res.createdSessionId, target);
    throw new Error("That code did not work");
  });

  if (factor != null)
    return (
      <Card
        title="Two-step verification"
        description={secondFactor.prompt(factor)}
        error={verify.error}
        footer={
          backup != null &&
          factor !== backup && (
            <Text.Text
              el="button"
              level="small"
              variant="link"
              onClick={() => setFactor(backup)}
            >
              Use a backup code
            </Text.Text>
          )
        }
      >
        <Form.Form<typeof codeSchema> {...codeMethods}>
          <Fields onSubmit={verify.run} disabled={verify.loading}>
            <Form.TextField
              path={codePath.code}
              label="Code"
              required={false}
              padHelpText={false}
              inputProps={{ autoFocus: true, autoComplete: "one-time-code" }}
            />
            <Button.Button
              type="submit"
              variant="filled"
              size="large"
              full="x"
              justify="center"
              status={verify.loading ? "loading" : undefined}
            >
              Verify
            </Button.Button>
          </Fields>
        </Form.Form>
      </Card>
    );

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
          <Button.Button
            type="submit"
            variant="filled"
            size="large"
            full="x"
            justify="center"
            disabled={clerk == null}
            status={login.loading ? "loading" : undefined}
          >
            Log in
            <Icon.Arrow.Right />
          </Button.Button>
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
