# Observability (T5.4)

Built in, no account needed:

- **Synthetic checks** run in the worker every 5 minutes (`health:synthetic`): API readiness,
  catalogue, search, a product page and each simulator. Results go to `synthetic_runs`.
  Two failures in a row open an incident and send `health_alert` to every admin; a pass resolves it.
- **Incident emails** (T10.3): with `ALERT_EMAIL`, `BREVO_API_KEY` and `EMAIL_FROM` set, one real email when an
  incident opens and one when it is over. Customer messages stay in the test inbox (`PROVIDER_EMAIL=sim`).
- **Error tracking** (T10.3): with `SENTRY_DSN` set, every error the API and worker log goes to Sentry, without
  emails, phone numbers or passwords, and the same error at most once in 10 minutes. The web app posts its errors to
  `/api/v1/client-errors`, so one Sentry project covers both and shoppers load no extra script.
- **Admin health page** (`/admin/health`) shows last result, 24 h latency and 30-day uptime per check.
- **Daily jobs**: payment reconciliation against the gateway settlement (`recon_issues`),
  Electrons ledger invariant, retention purge. Failures open incidents the same way.

Optional free services (need your own accounts; nothing is created for you):

| Service | Free tier | Setup |
|---|---|---|
| Grafana Cloud (logs) | 50 GB logs/month | Create a stack, then run Alloy with `config.alloy` and set `GRAFANA_LOKI_URL`, `GRAFANA_LOKI_USER`, `GRAFANA_CLOUD_TOKEN`. |
| Sentry (errors) | 5k errors/month | Create one Go project, turn on its email alerts and put the DSN in `SENTRY_DSN`. Nothing to set for the web app. |
| UptimeRobot (external uptime) | 50 monitors, 5-minute checks | Add HTTP monitors for `https://<host>/api/v1/readyz` and the home page; alert to your email. This is the one that notices when the whole server is down. |

Keep tokens in `deploy/compose/.env` (git-ignored), never in this folder.
