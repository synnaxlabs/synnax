# Portal

The portal at `portal.synnaxlabs.com` issues licenses. Vercel's Git integration deploys
only `main`, to production. Other branches get no automatic preview; add the
`preview/portal` label to a pull request to deploy one. The Vercel build migrates the
database after it builds, so each migration must only add to the schema: the old
deployment serves on the new schema until the new one is promoted.

## Environments

| Environment | Database                 | Clerk                | Signs keys | Sends mail |
| ----------- | ------------------------ | -------------------- | ---------- | ---------- |
| Production  | Neon `portal`, `main`    | Production instance  | Yes        | Yes        |
| Preview     | Neon `portal`, `preview` | Development instance | Yes        | No, logs   |
| Development | Neon `portal`, `preview` | Development instance | Yes        | No, logs   |

Every preview shares the `preview` branch, so an unmerged migration never reaches
production. Previews sign with the production key, so a license key issued there works
on any Core but is recorded only in the `preview` branch. Previews are visible only to
members of the Vercel team, so the Desktop app cannot renew against one.

Previews and development send no mail, so an invitation reaches no one. Copy its link
from the team's Members tab instead.

## Development

```sh
pnpm --filter @synnaxlabs/portal dev
```

`.env` in this folder holds:

- `DATABASE_URL`: the `preview` branch of the Neon `portal` project.
- `PUBLIC_CLERK_PUBLISHABLE_KEY`, `CLERK_SECRET_KEY`: the Clerk development instance.
- `STAFF_ORG_ID`: the "Synnax Labs" organization in the development instance.
- `LICENSE_KMS_KEY_ARN`: the signing key. The portal signs as your AWS CLI identity,
  which needs `kms:Sign` and `kms:GetPublicKey` on it.
- `CLERK_WEBHOOK_SIGNING_SECRET`, `CRON_SECRET`: any random strings.

## Setup

These steps run once. They create the Vercel project `portal` and the services it uses.

### Signing

The KMS key `alias/synnax-license-signing` signs every license key a Core accepts. The
portal signs through an AWS role that production and preview deployments of the project
can assume with Vercel's OIDC tokens, so no AWS secret is stored. With an AWS CLI
identity that can manage IAM, run:

```sh
site/portal/scripts/create_signing_role.sh
```

It prints `AWS_ROLE_ARN` and `LICENSE_KMS_KEY_ARN` for production and preview.

The key spec of the KMS key sets the algorithm in the header of each license key, and
`LICENSE_KID` names the public key that the Core checks it with. A Core accepts
`ML_DSA_87` and `ML_DSA_44` keys. Make a new key with `--key-spec ML_DSA_87`. Before the
portal signs with a new key, add its public key to the anchors in
`core/pkg/service/license/key.go` under a new `LICENSE_KID`, and release that Core. An
older Core refuses a key that the new key signs, so switch the portal only after
customers run a Core that trusts it.

### Neon

The Neon project `portal` comes from the Vercel Marketplace. Connect it to the `portal`
project for production only, which sets `DATABASE_URL` there. Create one branch named
`preview` from `main`, and set its connection string as `DATABASE_URL` on the preview
and development environments.

Before the first production deploy, with the production URL in the shell, run:

```sh
pnpm --filter @synnaxlabs/portal db:migrate
STAFF_ORG_ID=org_xxx pnpm --filter @synnaxlabs/portal create-internal-organization
```

It creates the Synnax Labs organization every internal license belongs to. It must run
before anyone opens the portal, which otherwise adopts the organization under a new key.

### Clerk

The Clerk application `Synnax` comes from the Vercel Marketplace with the production
domain `synnaxlabs.com`. The domain is fixed when the application is created. Connect it
to the `portal` project for every environment: it sets `CLERK_SECRET_KEY` and
`NEXT_PUBLIC_CLERK_PUBLISHABLE_KEY`, from the development instance on preview and
development and from the production instance on production. The portal reads the
publishable key as `PUBLIC_CLERK_PUBLISHABLE_KEY`, so copy it to that name in each
environment.

In each instance:

1. Organizations: enable them with membership optional. The portal creates a user's
   personal organization after sign-in, so a required membership loops sign-in. Create
   the team organization "Synnax Labs" and give every staff member the admin role. Its
   id is that environment's `STAFF_ORG_ID`. Register every other team from the portal's
   Admin tab.
2. Sign-in options: Google and Microsoft. Production needs its own OAuth credentials for
   both, with the redirect URLs the dashboard shows.
3. User model: turn on first and last name. Without it, email sign-up fails with
   "first_name is not a valid parameter for this request."

In the production instance only:

1. Domains: add the DNS records it asks for. `src/middleware.ts` allows its Frontend API
   host, `clerk.synnaxlabs.com`.
2. Webhooks: add an endpoint at `https://portal.synnaxlabs.com/api/webhooks/clerk`
   subscribed to `user.created`, `user.deleted`, `organization.created`, and
   `organization.updated`. Its signing secret is `CLERK_WEBHOOK_SIGNING_SECRET`.

Previews receive no webhooks. The portal creates organizations on first use instead.

### Resend

Verify the `synnaxlabs.com` sending domain and create an API key with send permission
for it. Set it as `RESEND_API_KEY` on production only. Issue, expiry, revocation, and
restoration notices go out from `MAIL_FROM`.

### Slack

Create a Slack app with an incoming webhook for the staff channel. Set the webhook URL
as `SLACK_WEBHOOK_URL` on production only. The portal posts each new account, each first
Desktop login, each user's first Desktop use of a day, each refused activation, a recap
of each Desktop visit (a user's sessions in all windows, until 30 minutes idle), and a
daily digest of Desktop use. Previews and local development log each post instead.

### PostHog

Create a PostHog personal API key with query read access to the Desktop project
(621680). Set it as `POSTHOG_API_KEY` on production only. The session recaps read it.

### Vercel

Create the project `portal` from the `synnaxlabs/synnax` repository with root directory
`site/portal`, production branch `main`, files outside the root directory included, and
OIDC federation in team issuer mode. `vercel.json` sets the install, build, and cron.

| Variable                       | Production      | Preview and development  |
| ------------------------------ | --------------- | ------------------------ |
| `DATABASE_URL`                 | Neon `main`     | Neon `preview`           |
| `PUBLIC_CLERK_PUBLISHABLE_KEY` | Production key  | Development key          |
| `CLERK_SECRET_KEY`             | From Clerk      | From Clerk               |
| `STAFF_ORG_ID`                 | Production org  | Development org          |
| `CLERK_WEBHOOK_SIGNING_SECRET` | Webhook secret  | Random string            |
| `LICENSE_KMS_KEY_ARN`          | From the script | From the script          |
| `AWS_ROLE_ARN`                 | From the script | From the script, preview |
| `RESEND_API_KEY`               | Resend key      | Unset                    |
| `CRON_SECRET`                  | Random string   | Random string            |
| `SLACK_WEBHOOK_URL`            | Slack webhook   | Unset                    |
| `POSTHOG_API_KEY`              | PostHog key     | Unset                    |

Add the domain `portal.synnaxlabs.com`, and point a `portal` CNAME at the value Vercel
shows. Vercel Cron calls the daily expiry sweep, the Slack digest, and the session
recaps every 15 minutes on production with `CRON_SECRET`.

### CI license

Log in to the portal as staff, open Synnax Labs under Admin, issue a subscription of a
few months with one node and no channel cap labelled "CI", and use "Floating license
key" on it. Store it with `gh secret set SYNNAX_LICENSE_TOKEN < <file>`. Rotate it by
issuing a new one before the old one expires.
