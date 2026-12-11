# Access model, users and operations — what agents need to know

Collected from the work on authorization, roles, the users page, the edge
console login and production between October and December 2026. The code is
the source of truth; this file explains it and records decisions, prod facts
and incidents that the code doesn't show. Check facts marked with a date
against the current state before relying on them.

## 1. Cloud access model

### Where it lives

| Piece | Files |
| --- | --- |
| Roles, permissions, principal, grant normalisation | `internal/auth/roles.go` (+ `auth_test.go`) |
| Route table (every route has an access rule) | `internal/api/routes.go` |
| Login, throttle, bootstrap | `internal/api/auth.go`, `auth_handlers.go` |
| Session cookie and cache | `internal/api/auth_session.go` |
| Persistence adapter | `internal/api/auth_store.go`; tables in `internal/storage/auth.go` (mirror `migrations/017_auth.sql`) |
| Users API | `internal/api/users_handlers.go` |
| UI mirror of the model | `web/src/auth/permissions.ts` (roles, views, chat), `web/src/auth/useSession.ts` |
| Users page | `web/src/users/` |

The API enforces everything; the UI only hides what the API would refuse.
`permissions.ts` must stay in step with `roles.go`.

### Permissions

| Permission | Opens |
| --- | --- |
| `analytics.day` | «Система»: live data, day chart, weather, outages; telemetry window ≤ 49 h (`maxDayWindow`) |
| `analytics.full` | lifts the 49 h cap (month/year); also `/economics/monthly`, `/economics/annual` (analytics trend) and `/pv-plan-summary` |
| `economics.read` | «Економіка», tariffs read |
| `economics.write` | tariff and tariff-schedule edits, recompute, DAM price refresh — admin only |
| `control.monitor` | «Керування» to look at: edge status, desk state/day/view, offgrid, supply modes; plus the live-data routes (`day` rule is `analytics.day` OR `control.monitor`) |
| `control` | the rest of «Керування»: preview, modes, limits (`GET /edge/settings`), manifest journal, `/dispatch/effect` (with economics), the AI chat |
| `control.write` | confirm the УЗЕ plan, publish a manifest |
| `control.load` | save the expected load on the desk (`POST /dispatch/loads`) |
| `technical.write` | per-site limits (`PUT /edge/settings`), PV orientations |
| `service` | an organization's admin tools (passport, imports, exports, alert routing) |

An administrator of every organization (`admin` grant with no organization)
is the "global admin": users, site-wide alert, AI, PV-plan and FX settings.

### Roles (as of 11.12.2026)

| Role | UI label | Permissions |
| --- | --- | --- |
| `admin` | Адміністратор | all of the above |
| `economist` | Економіст | `economics.read` |
| `engineer` | Інженер | `analytics.day`, `analytics.full` |
| `control_engineer` | Інженер-керування | `analytics.day`, `analytics.full`, `control.monitor`, `control`, `control.write`, `control.load`, `technical.write` |
| `ceo`, `investor` | Генеральний директор, Інвестор | `analytics.day`, `analytics.full`, `economics.read`, `control.monitor`, `control` |
| `energy_operator` | Енергетик (оператор пульта) | `control.monitor` |
| `load_planner` | Планування споживання | `control.monitor`, `control.load` |

Decisions behind the matrix:

- The economist only views economics and tariffs (21.10): editing tariffs,
  recompute and DAM refresh were taken away; only `admin` has
  `economics.write`. The tariff form, the «Скинути» button and the version
  editor hide their controls in read-only mode.
- Both engineer roles see month and year in «Система» (29.10); they still have
  no «Економіка» view.
- CEO and investor see everything except admin tools and change nothing;
  their desk is read-only (`DispatchDesk readOnly`, no draft in
  `localStorage`).
- `energy_operator` (02.12) is the desk operator on a tablet: only
  «Керування» with «Стан», «План УЗЕ» (read-only, prices and tariffs shown)
  and «Журнал» (edge events only, no manifest journal). No «Режими»,
  «Обмеження», service menu, AI assistant or «Система».
- Invariant, enforced by `TestRolePermissions`: every role with `control` also
  has `control.monitor`.

### Routes, sessions, users

- `routes()` in `routes.go` is the single table the router is built from; a
  route can't exist without an access rule. Kinds: session, public (health,
  login/logout), edge (the handler checks the site's Bearer token). Rules are
  built with `need(...)`, `.on(method, ...)`, `onOrg`/`onSite`/`onAnyOrg`,
  `dayWindow`, `globalOnly`.
- State-changing requests need the `X-Requested-With` header (CSRF).
- Session cookie `ses_session`: httpOnly, SameSite=Lax, Secure with
  `-cookie-secure`, 14 days sliding. Resolved sessions are cached in memory for
  30 s; the sliding expiry and `users.last_seen_at` are written back at most
  once a minute.
- Login throttle: 5 failures per normalised email lock it for 15 min; at most
  two bcrypt checks run at once. Passwords ≥ 10 characters.
- An empty database gets `admin`/`admin` (or `AUTH_BOOTSTRAP_EMAIL`/`_PASSWORD`),
  which can do nothing until it sets its own password. A password an admin
  sets for someone is temporary (`must_change_password`).
- Changing grants or the password, or disabling a user, signs them out
  everywhere; a rename does not.
- `DELETE /api/v1/users?user_id=` removes the user with sessions and grants
  (cascade). Refused with 409 for your own account and for the last enabled
  global admin.
- The edge uplink (`/api/v1/edge/batch|heartbeat|manifest`) is authenticated
  by a per-site Bearer token (`EDGE_SITE_TOKENS` in the cloud,
  `EMS_SITE_TOKEN_<SITE>` on the device); it needs no other auth.

### Users page (`?view=users`, global admins)

Search by name or email, filter by role (and «Без ролей»), sort by surname
(Ukrainian collation), by role (in `ROLES` order) and by last activity (most
recent first; never seen last). «Активність» shows `last_seen_at` in Kyiv
time. `users.last_seen_at` is kept by `InsertSession`/`TouchSession` with
`GREATEST(...)`, so it survives logout and session expiry; it was back-filled
from `sessions` on the first start.

### Adding a role — checklist

1. `internal/auth/roles.go`: the constant, `Roles`, `rolePermissions`; a
   permission if no existing one fits.
2. `internal/api/routes.go`: add the permission to exactly the routes the role
   needs; check list handlers that filter with `visibleTo`.
3. `internal/api/swagger.go`: role and permission enums. `README.md`: the role
   table.
4. `web/src/auth/permissions.ts`: `Permission`, `Role`, `ROLES` (label, hint),
   `VIEW_PERMISSIONS`, `CHAT_PERMISSIONS` if the chat route changes.
5. Hide what the role can't use (tabs, buttons, requests that would 403).
6. Tests: `TestRolePermissions`, rows in `TestAuthRouteMatrix`,
   `web/src/auth/permissions.test.ts`, a component test for the page.

## 2. Tablet performance of «Керування» (02.12)

The desk operator works on a tablet, and pages used to lag. Keep these when
editing:

- «Стан» polls `/current` every second. Only the live flow card should
  re-render: `EnergyChart`, `WeatherCard` and the status cards in
  `StateTab.tsx` are `memo`ized, and the props passed to them must stay stable
  (`useMemo`, no inline objects such as `planOverlay={{...}}`).
- «План УЗЕ»: the 1 s live-flow poll lives in `LivePowerBlock` inside
  `DispatchDesk.tsx`, so the desk and its SVG chart don't rebuild every
  second. Don't move `useLiveFlow` back into `DispatchDesk`.
- Every page is a `React.lazy` chunk (`web/src/App.tsx`). The shared bundle
  went from 1046 KB (287 KB gzip) to 235 KB (74 KB gzip).

## 3. Edge local console login (IoT2050, port 8081)

- Since 20.11 every console request needs HTTP Basic credentials:
  `internal/edge/consoleauth.go`; the salted PBKDF2 secret file is handled by
  `internal/edge/secret`. Set on the device as root:
  `/opt/ems-edge/ems-edge -config /etc/ems-edge/config.yaml -set-console-password`
  (login, default `operator`; password ≥ 10 characters, asked twice). It is
  stored next to `write_pin.json` as `console_password.json`, mode 0600, and
  applies without a restart. `local_ui.password_path` overrides the place.
- No password file: every request answers 503. POSTs also need
  `X-Requested-With` (the console page sends it).
- Lockout: 5 distinct wrong logins from one address lock that address for
  15 min (429, event `CONSOLE_LOGIN_LOCKED`). The same wrong login repeated
  counts once: the browser resends a mistyped password with every poll
  (status each 2 s), which on 27.11 locked the user out within 6–8 s (fixed in
  `488565f`).
- A matched login is remembered per stored hash, so the status poll skips
  PBKDF2 and a new password takes effect at once.
- Basic auth has no logout: close the browser fully (and delete a saved
  password). The user did not want a logout button. A second login prompt
  usually means a tab opened before the update, where the browser remembered
  the login for `/api/` only.
- On ЖЕ the console login is `admin` (set 20.11); the password stays with the
  user and is not written anywhere.
- The PIN that turns SmartLogger writing on is a separate secret
  (`-set-write-pin`); it remains a second factor.
- The console is plain HTTP inside the site LAN; the password travels base64
  encoded.

## 4. Production facts

- Dashboard: `https://ems.agroprosperis.com` → `10.201.50.10` (host
  `solar-logger`), resolved by the company's internal DNS. Certificate:
  wildcard `*.agroprosperis.com` from the internal CA
  `agroprosperis-DE-DC06-CA`, valid until 2031-09-01, so only corporate
  machines trust it. nginx has no `server_name`; the API runs with
  `-allow-origin *` and `-cookie-secure`. The domain is set only in DNS and
  the certificate, not in the code.
- Hosts, deploy steps, checksums and approvals: the deploy rule
  (`.cursor/rules/deploy-cloud-and-iot2050.mdc`).
- The only edge site is `ze` (ЖЕ, IoT2050 `10.28.40.88`; as of 02.12). Its edge
  telemetry lands under organization `ze-edge` (`EDGE_ORG_SUFFIX`).
- `edge_events` columns: `time, site_id, severity, code, message, context,
  batch_id`. Console login lockouts and overrides show up there.
- A full DB dump was taken before the 07.10 deploy changes:
  `itspec@10.201.50.10:~/backups/telemetry-2026-10-07.dump` (6.5 GB, sha256
  `4a5cf359783a905ee91dd8de4417d94cb87273520f7b28efff9698ad7723addd`).

## 5. Incidents and lessons

- 27.11, ЖЕ: console lockout from the browser resending a mistyped password
  on every poll. Count distinct wrong logins only (section 3).
- 02.12: an agent switched the shared checkout to its own branch while another
  session was working; the other session's commit landed on the wrong branch.
  It was moved back with a cherry-pick. Use `git worktree` for your own
  branches.
- Packages built on macOS carry `LIBARCHIVE.xattr.com.apple.provenance`
  headers; `tar` on the device warns and ignores them. Harmless.

## 6. Open requests

- «Які сторінки відвідував користувач» (asked 18.11): not implemented. Only
  `last_seen_at` exists. Open questions to the user: a summary on the users
  page or a full per-user journal; whether to record the object
  (`organization_id`) along with the section.
- Serving `/favicon.ico` on the edge console without a login (to avoid an
  extra prompt): offered, not done.
