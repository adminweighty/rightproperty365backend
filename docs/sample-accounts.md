# Sample accounts

Every account below exists in **development** (the API's in-memory stores, or a development
database seeded with `go run ./cmd/seed`) and on **staging** once `cmd/seed` has been run there
with `SEED_ALLOW_STAGING=yes-create-sample-accounts`. They are defined once, in
`internal/devseed`; `TestEveryRoleHasASampleAccount` fails if an account role or a platform role
loses its sample account.

## Signing in

- **Password.** Every sample account has the same password: the value of `DEV_SEED_PASSWORD`.
  - Development: the `DEV_SEED_PASSWORD` line of [`.env.example`](../.env.example) (copy it to
    `.env`).
  - Staging: the `seed-credentials` secret (at least 24 characters, never the development value).
    Ask whoever runs the staging deployment; it is not written down anywhere in this repository.
- **Sign-in code.** Signing in is two steps: the password, then a code. The sample addresses are
  `@example.test`, which can never receive mail and are never emailed (see "Sign-in code" in the
  README), so:
  - on **staging**, enter the **demo code** (`AUTH_DEMO_CODE`, set for staging by the team);
  - in **development**, either set `AUTH_DEMO_CODE` in `.env`, or read the six-digit code from the
    API log line `DEV MAIL (not sent): sign-in-code` (attribute `code`).
- **Where.** Customers and professionals sign in on the web's normal sign-in page
  (`POST /v1/auth/login`). Platform administrators can only use the administrator sign-in
  (`/admin/sign-in`, `POST /v1/admin/auth/login`); the normal sign-in refuses them.
- All accounts are email-verified and active. No account mixes a property seeker role
  (`CONSUMER`, `TENANT`) with any other role.

## Property seekers

| Email | Role(s) | What to look at when signed in |
| --- | --- | --- |
| `consumer@example.test` | `CONSUMER` (Prospective Buyer) | Seeker dashboard; *My appointments*: five upcoming (one with a new time proposed by the agent, to accept) and one past |
| `tenant@example.test` | `TENANT` (Prospective Tenant) | Seeker dashboard; *My appointments*: consultations with a property manager, a developer (confirmed) and a plumber; a replied enquiry to Sample Plumbers it may review (`/v1/me/reviews`) |

## Real estate professionals and agencies

| Email | Role(s) | What to look at when signed in |
| --- | --- | --- |
| `agent@example.test` | `AGENT`; `AGENT` at Sample Estates | Professional dashboard; listings 1, 2 and 5; appointments inbox (viewings and a consultation); profile `agents/tendai-ncube` |
| `estates.agent2@example.test` | `AGENT`; `AGENT` at Sample Estates | Listings 7, 10 and 17; two viewing requests (one with a new time proposed) |
| `sales.agent@example.test` | `SALES_AGENT`; `AGENT` at Sample Estates | Professional dashboard of an agent with no assigned listings yet (empty inbox) |
| `lettings.agent@example.test` | `LETTINGS_AGENT`; `AGENT` at Sample Estates | As above, for a lettings agent |
| `estates.owner@example.test` | `AGENCY_OWNER`; `OWNER` of Sample Estates | Every request and appointment of the agency (and assigning them to members); *Team*: members (change role, suspend, remove), a pending invitation, a pending join request, the audit trail; profiles `agencies/sample-estates`, `agents/rudo-moyo`; logo upload |
| `agency.admin@example.test` | `AGENCY_ADMIN`; `MANAGER` at Sample Estates | The agency's requests and appointments (a manager sees them all and assigns them), *Team* within a manager's limits (invites and manages agents and staff only, decides their join requests); receives agency enquiries |
| `agency.staff@example.test` | `AGENCY_STAFF`; `STAFF` at Sample Estates | A staff member's view: little to act on, no team pages (403), cannot be assigned requests |
| `commercial.agent@example.test` | `AGENCY_OWNER`; `OWNER` of Sample Commercial | Listings 3 and 13 |
| `land.agent@example.test` | `AGENCY_OWNER`; `OWNER` of Sample Land Agents | Listings 4, 14 and 15 |
| `realty.agent@example.test` | `AGENCY_OWNER`; `OWNER` of Sample Realty | Listings 8, 9, 16 and 18 |
| `bulawayo.agent@example.test` | `AGENCY_OWNER`; `OWNER` of Sample Homes Bulawayo | Listings 11 and 12 |
| `sample-homes-london@example.test` | `AGENCY_OWNER`; `OWNER` of Sample Homes London (GB) | The UK listings 19, 20 and 21 (one is a short stay) |
| `agent-b@example.test` | `AGENT`; `AGENT` at Second Street Realty | An agency with no listings: proves organisations cannot see each other's data |
| `sample-property-management@example.test` | `PROPERTY_MANAGER`; owner of Sample Property Management | Profile `property-managers/sample-property-management`; a consultation request from the tenant |
| `sample-law-chambers@example.test` | `SOLICITOR`; owner of Sample Law Chambers (law firm) | Profile `solicitors/sample-law-chambers`; a consultation request from the consumer |

## Property owners

| Email | Role(s) | What to look at when signed in |
| --- | --- | --- |
| `seller@example.test` | `PRIVATE_SELLER` (approved direct owner) | Direct-owner dashboard; listing 6 (requests sent for it arrive in this inbox) |
| `landlord@example.test` | `LANDLORD` (approved direct owner) | Direct-owner dashboard with nothing listed yet |

## Other property businesses

| Email | Role(s) | What to look at when signed in |
| --- | --- | --- |
| `sample-falls-stays@example.test` | `HOST`; owner of Sample Falls Stays | Short stays 22 and 24 (24 is in Mauritius); availability calendars |
| `sample-showrooms@example.test` | `HOST`; owner of Sample Showrooms | Short stay 23 and its calendar |
| `sample-developments@example.test` | `DEVELOPER`; owner of Sample Developments | Profile `developers/sample-developments`; a confirmed consultation with the tenant; development projects `ZW/borrowdale-heights` (published, with a linked listing) and `ZW/ruwa-gardens-estate` (draft) (API 0.44.0) |
| `sample-plumbers@example.test` | `SERVICE_PROVIDER`; owner of Sample Plumbers | Profile `service-providers/sample-plumbers` (rating 4.5 from 2 reviews); a consultation request from the tenant; received reviews, one to reply to |

Every other business profile has an owner too, at `<profile slug>@example.test` (for example
`sample-electricians@example.test`, `sample-conveyancing-attorneys@example.test`,
`sample-stays-edinburgh@example.test`): see the README table.

## Tradesmen directory (API 0.68.0)

The seed fills the Tradesmen directory (`internal/devseed/tradesmen.go`): every seeded category has
at least two providers, and several providers span categories. Running the seed again puts every
listing below back to this selection. Nothing here is written by a migration or in production.

**Listed** (one account of every eligible role; the listing uses the profile named):

| Email | Role | Listed profile | Categories (services) |
| --- | --- | --- | --- |
| `sample-developments@example.test` | `DEVELOPER` | `developers/sample-developments` | Building and Construction (builders, roofing, paving); Architects and Surveyors (architects, structural engineers) |
| `sample-property-management@example.test` | `PROPERTY_MANAGER` | `property-managers/sample-property-management` | Property Maintenance (handyman, pest control, pool maintenance); Landscaping and Gardening (garden maintenance); Cleaning (domestic cleaning) |
| `sample-falls-stays@example.test` | `HOST` | `hosts/sample-falls-stays` | Cleaning (domestic, carpet); Landscaping and Gardening (garden maintenance) |
| `sample-law-chambers@example.test` | `SOLICITOR` | `solicitors/sample-law-chambers` | Legal and Professional (legal and conveyancing) |
| `realty.agent@example.test` | `AGENCY_OWNER` | `agencies/sample-realty` | Architects and Surveyors (valuations, land surveyors); Property Maintenance (removals); Cleaning (office cleaning) |
| `tradesman.agency.admin@example.test` | `AGENCY_ADMIN`; `MANAGER` at Sample Realty | `agencies/sample-realty` (the same listing as its owner) | as above |
| `agent@example.test` | `AGENT` | `agents/tendai-ncube` | Architects and Surveyors (valuations); Interior Design (interior designers, curtains and blinds) |
| `tradesman.sales.agent@example.test` | `SALES_AGENT`; owner of Sample Home Staging | `service-providers/sample-home-staging` | Interior Design (interior designers, kitchen fitting, flooring); Building and Construction (painting) |
| `tradesman.lettings.agent@example.test` | `LETTINGS_AGENT`; owner of Sample Cleaners | `service-providers/sample-cleaners` | Cleaning (domestic, office, carpet, waste removal); Property Maintenance (pest control) |
| `tradesman.agency.staff@example.test` | `AGENCY_STAFF`; owner of Sample Security | `service-providers/sample-security` | Security (alarm systems, CCTV, security guards, gates and automation) |
| `tradesman.landlord@example.test` | `LANDLORD`; owner of Sample Gardens | `service-providers/sample-gardens` | Landscaping and Gardening (landscaping, garden maintenance, tree felling, irrigation) |
| `tradesman.seller@example.test` | `PRIVATE_SELLER`; owner of Sample Builders | `service-providers/sample-builders` | Building and Construction (builders, roofing, tiling, carpentry, painting) |
| the ten `SERVICE_PROVIDER` owners (`sample-plumbers@`, `sample-rapid-plumbing@`, `sample-electricians@`, `sample-sparks@`, `sample-solar-installers@`, `sample-sun-power@`, `sample-borehole-drillers@`, `sample-conveyancers@`, `sample-valuers@`, `sample-movers@`) | `SERVICE_PROVIDER` | their own profile | their trade first, plus related services: plumbers add geysers and drain cleaning (Rapid Plumbing also handyman); electricians add generators and air conditioning; Sparks adds alarms, CCTV and electric fencing; the solar installers add generators (and electrical); the borehole drillers add irrigation and plumbing; the valuers add quantity and land surveyors; the movers add waste removal and handyman; the conveyancers offer conveyancing only |

The five `tradesman.*` business owners and the second Sample Realty manager exist only for this
directory, so that the earlier accounts of those roles keep showing what they always showed.

**Deliberately NOT listed** (eligible; for trying "List my services" from nothing):

| Email | What opting in does |
| --- | --- |
| `estates.agent2@example.test` (`AGENT`) | Reuses the agent profile `agents/chipo-dube`. The seed removes a listing left on it |
| `estates.owner@example.test` (`AGENCY_OWNER`), `agency.admin@example.test` (`AGENCY_ADMIN`) | Reuse `agencies/sample-estates` (both edit the same listing). The seed removes a listing left on it |
| `landlord@example.test`, `seller@example.test`, `sales.agent@example.test`, `lettings.agent@example.test`, `agency.staff@example.test`, `agent-b@example.test` | No profile: opting in asks for the business details and creates a service business. The seed does not remove a business made this way |

**Refused**: `consumer@example.test` and `tenant@example.test` (seekers) have no services and get
`403 TRADESMEN_NOT_ELIGIBLE`.

## Awaiting verification

| Email | Role(s) | What to look at when signed in |
| --- | --- | --- |
| `pending.provider@example.test` | `SERVICE_PROVIDER`, **pending** | Its onboarding application is **submitted** with sample documents: review it as an administrator |
| `pending.agent@example.test` | `AGENT`, **pending** | Its onboarding application is still a **draft**: fill it in and submit |
| `joining.agent@example.test` | `AGENT`, **pending** (Jamie Joiner) | A **join request**: its application to join Sample Estates is **submitted** with sample documents. Sample Estates' owner or manager decides it on the *Team* page (`/v1/agent/organisations/{id}/join-requests`), or an administrator does; whoever is first wins |

## Team samples (Sample Estates)

- **A pending invitation** to `invited.agent@example.test` (no account) as `AGENT`, sent by Rudo
  Moyo, shown in the *Team* page's invitations. Only the SHA-256 of a random token is stored, so
  nobody has its link. To try accepting an invitation, invite an address yourself: in development
  the link is printed by the API log line `DEV MAIL (not sent): team-invitation`; sign up with that
  address (any non-seeker role), then open the link.
- **A pending join request** from `joining.agent@example.test` (above).
- Seeded in memory by the API in development and by `cmd/seed` (needs migration 0021); neither
  emails anyone.

## Lease samples

- **Approved sample templates** "Sample residential lease (Zimbabwe)" and "... (United Kingdom)". Their legal
  review reads "SAMPLE — not reviewed by a lawyer; for demonstration on staging only": they exist to try the
  screens and must never be offered to real customers. Manage them as `admin.content@example.test` (or
  `admin@example.test`) under `/v1/admin/lease-templates`.
- **A draft lease** `RPL-2026-900001` by `agent@example.test` (Tendai Ncube) on listing 2 (Two-bedroom garden
  apartment), landlord `landlord@example.test`, tenant `tenant@example.test`: open it under *Leases*, edit it,
  download its PDF. Its agency's owner and manager see it too; another agent of the agency does not.
- **Documents out for signature** (sent by `agent@example.test`): the uploaded "Sample inventory and condition
  report" (`RPA-2026-900001`: `tenant@example.test` signs first, then `landlord@example.test` approves,
  `estates.owner@example.test` in copy) and the lease `RPL-2026-900002` on listing 5 (`RPA-2026-900002`: landlord
  and tenant sign in any order). Nobody has the seeded links: sign in as the tenant or the landlord, open
  *Documents to sign* (`GET /v1/me/signing-requests`, then `POST /v1/me/signing-requests/{id}/link`), ask for the
  code and enter the **demo code** on staging (in development, the code is in the API log line
  `DEV MAIL (not sent): agreement-signing-code`, or set `AUTH_DEMO_CODE`).
- Seeded in memory by the API in development and by `cmd/seed` (needs migrations 0022 and 0023).

## Lead funnel (API 0.38.0)

No account changed. The seed adds 24 received property requests (`LFDEMO01`..`LFDEMO24`, guests
`lead01@example.test`..) with stage histories over the four weeks before it runs:

- `estates.owner@example.test`: `GET /v1/agent/organisations/{Sample Estates id}/reports/lead-funnel` shows 21
  requests: 4 converted (one later closed), 6 closed without converting, 2 at follow-up, 7 never answered.
- `agent@example.test` (Tendai Ncube) and `estates.agent2@example.test` (Chipo Dube): the same route shows their
  own requests plus the unassigned organisation inbox, as their inbox does.
- `seller@example.test` (Grace Mhlanga): `GET /v1/me/reports/lead-funnel` shows the 3 requests on listing 6.
- The requests also appear in each person's request inbox. Re-running the seed rewrites them with fresh dates.

## Marketing preferences (API 0.37.1)

No account changed. `GET /v1/me/marketing-preferences` shows:

- `consumer@example.test`: opted in at registration (web, `marketing-2026-01`), one record.
- `tenant@example.test`: opted in at registration (web), then opted out from the app: opted out, two records.
- Every other sample account: never chose (`marketing_opt_in` false, no record).

## Listing packages (API 0.37.0)

No account changed. The development seed adds Starter (20 active listings, the default), Business (40) and
Professional (60) in ZW and GB, with **sample** prices, and gives **Sample Estates** Business in ZW. So:

- `estates.owner@example.test` (or any Sample Estates member, STAFF included): `/v1/agent/organisations/{Sample Estates id}/package`
  shows Business, assigned.
- `agent-b@example.test`: Second Street Realty is on the Starter default with nothing live.
- `seller@example.test`: `/v1/me/package` shows the Starter default with listing 6 counted.
- `admin@example.test`, `admin.platform@example.test`: `/v1/admin/packages` for every market; `admin.market@example.test`
  manages ZW only. The admin listing review screen shows the advertiser's usage before approving.

## Platform administrators (administrator sign-in only)

| Email | Platform role | What to look at when signed in |
| --- | --- | --- |
| `admin@example.test` | `SUPER_ADMIN` | Every section of the admin overview; onboarding review; routing exceptions |
| `admin.platform@example.test` | `PLATFORM_ADMIN` | Admin overview; onboarding review; routing exceptions |
| `admin.market@example.test` | `MARKET_ADMIN` for market **ZW** | The same, limited to Zimbabwe; the ZW legal document DRAFTs (`/v1/admin/legal?market=ZW`, preview with `/v1/legal/{kind}?market=ZW&preview=true`; never GLOBAL) |
| `admin.moderator@example.test` | `MODERATOR` | Onboarding review (approve, reject, request changes) |
| `admin.support@example.test` | `SUPPORT` | Routing exceptions; every lease, read-only (`/v1/admin/leases`); the overview sections support covers |
| `admin.finance@example.test` | `FINANCE_ADMIN` | The overview sections finance covers; the tax rules (`/v1/admin/tax-rules`: the SAMPLE ZW VAT 15% and GB VAT 20%, applied nowhere; API 0.43.0) |
| `admin.content@example.test` | `CONTENT_ADMIN` | The lease template library (`/v1/admin/lease-templates`); the legal documents of every market (`/v1/admin/legal`: GLOBAL placeholders marked DRAFT, ZW and GB DRAFT copies; API 0.43.0); the overview sections content covers |
| `admin.mfa@example.test` | `PLATFORM_ADMIN` | **Enrolled in MFA** (API 0.40.0): the three-step administrator sign-in (password, emailed or demo code, then the authenticator or a recovery code). See below |

Administrators cannot reset their password by email; on a database use
`go run ./cmd/adminctl set-password --email ...`.

### Administrator MFA (development and staging only)

`ADMIN_MFA_REQUIRED` is `false` in development and staging by default, so every sample
administrator above signs in with the password and the code, and may set up an authenticator app
at `/v1/admin/auth/mfa/totp/setup`. Only `admin.mfa@example.test` is **already enrolled**, so the
web's third step can be tried:

- **Authenticator secret** (add it to Google Authenticator, Microsoft Authenticator, 1Password,
  `oathtool --totp -b ...` and so on by hand: issuer `RightProperty365`, account
  `admin.mfa@example.test`, SHA-1, 6 digits, 30 seconds):

  `JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP`

- **Recovery codes** (each works once, until the account is seeded again):
  `devrc-aaaa2`, `devrc-bbbb3`, `devrc-cccc4`, `devrc-dddd5`, `devrc-eeee6`, `devrc-ffff7`,
  `devrc-gggg8`, `devrc-hhhh9`, `devrc-jjjj2`, `devrc-kkkk3`.

**These values are FIXED, PUBLIC and DEVELOPMENT-ONLY.** They exist only in the API's in-memory
development stores and in databases written by `cmd/seed`, which refuses to run in production
(`devseed.CheckEnvironment`). On a database the seed seals the secret with `MFA_ENCRYPTION_KEY`, so
it must be the same key the API uses (in development without a key both use the fixed development
key); outside development without a key the account is simply not enrolled. The demo code
(`AUTH_DEMO_CODE`) only answers the emailed-code step, never the authenticator step. If the account
gets locked out (five wrong codes on one sign-in), just sign in again; a SUPER_ADMIN
(`admin@example.test`) can also reset it with `POST /v1/admin/users/{id}/mfa/reset`.
