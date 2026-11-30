# API versioning and deprecation policy

The HTTP API lives under `/api/v1` and is described by `api/openapi.yaml`. The web app's client is
generated from that file, and CI fails when the two drift apart. This policy keeps every client
(today the web app; later a mobile app or partners) working while the API evolves.

## Changes allowed in v1 at any time

These never break an existing client:

- A new endpoint, a new optional request field or query parameter, a new response field.
- A new value in a list that clients only display (for example a new notification type).
- Relaxing a limit (a longer maximum length, a higher page size).

Clients must ignore response fields they do not know.

## Breaking changes need a new version

Removing or renaming a field or endpoint, changing a field's type or meaning, making an optional
field required, or tightening validation is a breaking change. It goes into `/api/v2`:

1. `/api/v2` is served next to `/api/v1` from the same code, with its own section in the OpenAPI file.
2. The web app moves to v2 in the same release (it is deployed with the backend).
3. Each v1 endpoint that v2 replaces answers with `Deprecation: true` and
   `Sunset: <date>` headers (RFC 9745 and RFC 8594) and a `Link` to the v2 documentation.
4. v1 keeps working for **at least 90 days** after the deprecation is announced to API users, or 180 days
   once a mobile app exists (app-store updates are slow).
5. After the sunset date, v1 answers `410 Gone` with a problem body that points to v2.

## Database changes follow the same idea

A release must work with the schema of the release before it, so a rollback is always safe:
add new columns or tables first and remove old ones in a later release ("expand, then contract").
CI enforces this (`scripts/check-migrations.sh`); a deliberate exception carries
`-- migration-safety: reviewed <reason>` in the migration.

## Configuration instead of releases

Business rules that change often (commission, GST, fees, reward rates, limits) are admin settings
with history (`/admin/settings`), not code, so most "requirement changes" need no deploy at all.
