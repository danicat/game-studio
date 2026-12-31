# Gemini Game Jam Cloud Hub and Stage Playtest Platform

**Verdict: Build the Jam Hub as a dedicated Go service on Cloud Run at `jam.danicat.dev` backed by Firestore, and connect attendee coding agents through the existing local `game-studio` MCP server over HTTPS.**

This design keeps `danicat.dev` (static Hugo on GitHub Pages) untouched, scales to zero between events, preserves 100% offline local development in `game-studio`, and gives organizers a projector-ready stage dashboard with one-click playtesting and live judge scoring.

> [!NOTE]
> **Verified baseline vs. GDD-0009:** `GDD-0009` is not committed in this repository or sibling local checkouts. Reconciliation in Section 5 is anchored directly to the verified `game-studio` v0.12.0 codebase (`mcp/server.go`, `mcp/playtest/builder.go`, `mcp/playtest/runner_http.go`, and `mcp-app-kit` two-tier settings and auth store).

---

## 1. System Architecture

Responsibilities split cleanly across two runtimes:

1. **Attendee machine (`game-studio` local MCP server):** Compiles Go/Ebitengine games to WebAssembly, runs local Playtest DVR, executes `gcloud run deploy`, stores per-jam credentials on disk, and calls the Jam Hub over HTTPS.
2. **Hosted Jam Hub (`jam.danicat.dev` on Cloud Run):** Stores jam state, attendee entries, and judge scores in Firestore; serves embedded workshop Markdown docs; probes submitted URLs for liveness; and hosts the Organizer Control Room and Stage Playtest web app backed by 5–10 second HTTP polling.

```mermaid
flowchart LR
    Agent["Attendee Coding Agent"] --> LocalMCP["game-studio MCP Server (Local Go)"]
    LocalMCP --> LocalBuild["Go WASM Compiler + Local Playtest"]
    LocalMCP -->|"gcloud run deploy"| AttendeeCR["Attendee Cloud Run Service (*.run.app)"]
    LocalMCP -->|"HTTPS JSON + Bearer Token"| JamHub["Jam Hub on Cloud Run (jam.danicat.dev)"]
    JamHub --> Firestore["Firestore (Jams, Entries, Scores)"]
    JamHub --> EmbeddedDocs["Embedded Workshop Docs (go:embed)"]
    JamHub -->|"Health Probe (HEAD/GET)"| AttendeeCR
    Organizer["Organizer Browser / Stage Projector"] -->|"Google OIDC / IAP + 5-10s Poll"| JamHub
    Organizer -->|"Sandboxed Playtest Iframe"| AttendeeCR
```

### Key Architectural Decisions

| Decision | Chosen Approach | Rationale |
| :--- | :--- | :--- |
| **Domain** | `jam.danicat.dev` (with redirect from `danicat.dev/jam`) | Matches `skills.danicat.dev` and `plugins.danicat.dev`. Keeps dynamic Cloud Run traffic separate from the static GitHub Pages blog. |
| **Runtime** | Single Go 1.26 binary on Cloud Run | Shares language, tooling, and `modelcontextprotocol/go-sdk` conventions with `game-studio`. Scales to zero between jams ($0 idle); set `min-instances=1` during live events to avoid cold starts. |
| **Database** | Firestore (Native mode) | Serverless pricing, atomic transactions for registration and scoring, and zero VPC or Cloud SQL idle cost. No Cloud Storage bucket is needed for Phases 1–3. |
| **Workshop Content** | Static Markdown compiled via `//go:embed` + single Firestore `announcement` field | Guides and Ebitengine genre recipes live in Git with zero CMS plumbing. Live updates during an event are a single text field on the jam document. |
| **MCP Topology** | Local `game-studio` MCP server calling Hub HTTPS API | Attendees install one plugin. Compilation, file access, and `gcloud` must run locally anyway, and offline workspaces never touch the network. |
| **Dashboard Updates** | 5–10 second HTTP polling | Avoids Cloud Run streaming connection limits and SSE reconnect logic while remaining effectively real-time for 20–150 attendees. |

### Data Model (Firestore Collections)

Three collections cover the full v1 lifecycle:

- **`jams/{jamId}`**: `slug`, `title`, `theme`, `status` (`draft | registration | active | voting | closed`), `joinCodeHash`, `announcement`, `announcementUpdatedAt`, `startsAt`, `endsAt`, `createdAt`.
- **`jams/{jamId}/entries/{entryId}`** (1:1 attendee/team record with optional embedded submission):
  - **Attendee fields:** `displayName`, `handle` (unique per jam, case-insensitive), `teamName`, `tokenHash` (SHA-256 of per-jam bearer token), `registeredAt`, `lastSeenAt`, `status` (`registered | submitted | disqualified`). Avoid storing personal emails.
  - **Embedded `submission` object (set on deploy/submit):** `title`, `pitch`, `genre`, `controls`, `liveUrl`, `deployTarget` (`cloud_run | hub_hosted`), `repoUrl`, `wasmSha256`, `wasmBytes`, `healthStatus` (`pending | healthy | unreachable`), `lastHealthCheckAt`, `stageOrder`, `demoed` (bool), `submittedAt`, `updatedAt`.
- **`jams/{jamId}/scores/{scoreId}`** (deterministic `scoreId = sha256(lower(judgeEmail) + ":" + entryId)` so each judge has at most one score per entry): `entryId`, `judgeEmail`, `criteria` (`fun`, `theme`, `craft`, `presentation`, each 1 to 5), `total`, `comment`, `updatedAt`.

### Authentication and Security Boundary

Two principals interact with `jam.danicat.dev` in v1:

1. **Organizer / Judge (Admin):** Authenticated via Google OIDC / Identity-Aware Proxy (IAP) restricted to an explicit allowlist of organizer and judge emails. All `/admin/*` and `/api/v1/admin/*` routes—including the Stage Playtest Deck—reject requests without a verified allowlisted identity.
2. **Attendee Agent (MCP Client):** Registers with the room's **Join Code** announced at kickoff. The Hub issues an opaque per-jam bearer token (`jam_tok_<32-bytes>`) and stores only its SHA-256 hash. The local `game-studio` server writes the token to `${PLUGIN_DATA}/jam-tokens.json` (file mode `0600`) and never prints it in tool output or chat history. Each token is bound to a single jam and entry, granting read access to jam status and workshop docs and write access only to its own entry and submission.

**Core isolation guardrails:**
- **SSRF-safe URL validation:** `liveUrl` must use `https://`, match an allowlisted host suffix (`*.run.app`, `*.a.run.app`, or `*.games.jam.danicat.dev`), and resolve to a public IP before the Hub runs a 5-second `HEAD`/`GET` liveness check.
- **Cross-origin iframe isolation:** Attendee games run on separate origins (`*.run.app` or `<entryId>.games.jam.danicat.dev`) inside a sandboxed iframe (`sandbox="allow-scripts allow-same-origin allow-pointer-lock"`). `allow-same-origin` lets the game fetch its own `game.wasm` without an opaque `null` origin breaking CORS, while separate origins prevent attendee JavaScript from reading organizer cookies or IAP sessions on `jam.danicat.dev`.
- **Capacity protection:** Rely on Cloud Run concurrency and max-instances limits plus join-code gating for v1 rather than building custom rate-limiter middleware.

---

## 2. Attendee MCP Contract: Registration and On-Demand Content

Add four model-callable MCP tools to `game-studio`, all lazy-loaded in `mcp_config.json` so non-jam users pay zero prompt overhead.

| Tool | Purpose | Key Inputs | Key Outputs (Non-Secret) |
| :--- | :--- | :--- | :--- |
| `jam_register` | Join an active jam and bind the current workspace | `workspace`, `jamSlug`, `joinCode`, `displayName`, `handle`, `teamName`, `hubUrl` (optional) | `jamTitle`, `theme`, `status`, `endsAt`, `entryId`, `workspaceBound` |
| `jam_status` | Check jam clock, theme, live announcement, and submission health | `workspace` (optional) | `remainingMinutes`, `status`, `announcement`, `submissionStatus`, `liveUrl` |
| `jam_docs` | Browse and read embedded workshop guides and genre recipes | `action` (`list \| read`), `slug`, `category`, `workspace` (optional) | Catalog list (with current announcement) or full Markdown guide |
| `jam_deploy` | Compile WASM, deploy to Cloud Run, and submit (or register an existing `liveUrl`) | `workspace`, `pkg`, `title`, `pitch`, `genre`, `controls`, `gcpProject`, `region`, `liveUrl` (optional), `repoUrl` (optional) | `liveUrl`, `healthStatus`, `wasmBytes`, `deployDurationMs`, `entryId` |

### End-to-End Registration Flow

1. Organizer announces the Jam Slug and Join Code on stage (for example, `gophercon-2026` and `GOPHER42`).
2. Attendee tells their agent: *"Register me for gophercon-2026 as @alex with join code GOPHER42."*
3. Agent calls `jam_register`. The local `game-studio` server sends `{joinCode, displayName, handle, teamName}` to `POST /api/v1/jams/{slug}/register` (attaching any existing saved bearer token for that jam in the `Authorization` header).
4. Hub validates the join code and registration window inside a Firestore transaction:
   - **New handle (no token):** Creates the entry document and returns `{entryId, token, jam}`.
   - **Duplicate handle without a valid bearer token:** Rejects with `409 Conflict` so the shared room `joinCode` cannot be used to hijack another attendee's entry.
   - **Existing valid bearer token:** Updates that attendee's own metadata (`displayName`, `handle`, `teamName`) idempotently without rotating the token or touching an existing submission (still returning `409 Conflict` if changing to a handle owned by another entry).
5. `game-studio` saves `token` (when issued) in `${PLUGIN_DATA}/jam-tokens.json`, saves the non-secret binding (`hubUrl`, `jamSlug`, `entryId`) in the workspace tier of `mcp-app-kit/settings`, and returns the jam title, theme, and deadline.

### On-Demand Workshop Content (`jam_docs`)

Workshop guides, rules, and Ebitengine genre recipes (platformer, bullet-heaven, top-down RPG, puzzle) are served on demand instead of bloating system prompts:

- **Progressive disclosure:** `jam_docs(action: "list")` calls `GET /api/v1/jams/{slug}/docs` and returns a compact index of slugs, categories, one-line summaries, and the jam's current `announcement`.
- **Direct guide reads:** `jam_docs(action: "read", slug: "recipe-bullet-heaven")` calls `GET /api/v1/jams/{slug}/docs/{docSlug}` and returns the full Markdown guide from the Hub's `//go:embed` content bundle (each guide is kept concise and scoped to one topic).
- **Zero CMS overhead:** Organizers maintain guides as plain Markdown files in the `jam-hub` Git repo and push live event updates by editing the single `announcement` field in the Organizer Control Room.

---

## 3. Automated Cloud Run Deployment and Submission

The unified `jam_deploy` tool handles both full one-command Cloud Run deployment and metadata/URL submission.

### Primary Flow: Local Build + `gcloud run deploy`

This is the standard path for Gemini / Google Cloud workshops where attendees have a configured GCP project (personal billing or workshop credits) verified during event setup:

1. **Pre-flight check:** Verify `gcloud` is installed, authenticated (`gcloud auth list`), and has a configured project and region (or use the `gcpProject` / `region` tool inputs). If anything is missing, fail immediately with exact setup commands rather than stalling mid-build.
2. **Compile locally:** Reuse `playtest.Service.CompileGoWasm` (`GOOS=js GOARCH=wasm go build`) and `ResolveWasmExecJsPath`. Compiler errors return structured diagnostics matching `playtest_workspace`.
3. **Stage a minimal static container bundle** inside `${PLUGIN_DATA}/deploy-staging/{buildId}/`:
   - `game.wasm` (compiled binary)
   - `wasm_exec.js` (matched to the local Go toolchain)
   - `index.html` (responsive 16:9 click-to-boot shell with Web Audio unlock overlay and loading indicator)
   - `Dockerfile` (`FROM nginx:alpine`) + minimal `nginx.conf` listening on port `8080`, serving `Content-Type: application/wasm`, gzip compression, and `Cache-Control: public, max-age=300`
4. **Deploy to Cloud Run:**
   ```bash
   gcloud run deploy jam-<slug>-<handle> \
     --source <stagingDir> \
     --project <project> \
     --region <region> \
     --allow-unauthenticated \
     --port 8080 \
     --memory 256Mi \
     --max-instances 3 \
     --quiet \
     --format json
   ```
5. **Verify and submit:** Parse `status.url`, verify `200 OK`, and call `PUT /api/v1/jams/{slug}/entries/me/submission` with `title`, `pitch`, `genre`, `controls`, `liveUrl`, `wasmSha256`, and `wasmBytes`. The Hub runs its own SSRF-safe health probe and marks the entry `healthy`.

### Pre-Deployed URL Bypass (`liveUrl` Parameter)

When an attendee passes `liveUrl` to `jam_deploy`, the tool skips local compilation and `gcloud run deploy` and calls `PUT /api/v1/jams/{slug}/entries/me/submission` directly. This covers two common cases with zero extra tools:
- Updating submission metadata (`title`, `pitch`, `controls`, `repoUrl`) after a deploy.
- Submitting a Cloud Run service deployed from Cloud Shell when local Wi-Fi or workstation permissions block `gcloud` builds.

### Optional Phase 4 Extension: Hub-Hosted WASM (`target: "hub_hosted"`)

For short drop-in community meetups where attendees do not have GCP billing accounts or workshop credits, Phase 4 adds an opt-in Hub-Hosted WASM mode: `jam_deploy` compiles locally, uploads the static bundle (capped at 25 MB compressed) via a short-lived signed Cloud Storage URL, and serves it from an isolated origin (`https://<entryId>.games.jam.danicat.dev`) via a lightweight static Cloud Run router.

---

## 4. Organizer Admin Dashboard and Stage Playtest Platform

The Jam Hub web app exposes three focused views under `/admin/jams/{slug}/*` (all behind organizer/judge IAP) that refresh automatically every 5–10 seconds via standard JSON polling (`GET /api/v1/admin/jams/{slug}/snapshot`).

### Organizer Control Room (`/admin/jams/{slug}`)

- **Jam lifecycle bar:** One-click transitions (`Registration -> Active -> Voting -> Closed`), theme reveal toggle, live countdown timer, and a single announcement text box that updates `jams/{jamId}.announcement` for attendee agents.
- **Entry and submission table:** Live rows showing Handle/Team, Status (`Registered`, `Submitted`, `Healthy`, `Unreachable`), Game Title, WASM Size, and Last Updated, with a filter for `Ready for Stage` vs. `Missing Submission`.
- **Pre-stage health sweep:** One button re-probes every submitted `liveUrl` before demos start to catch broken links and warm up Cloud Run instances.
- **Stage queue:** Reorderable playlist of healthy submissions with a `Demoed` toggle to track presentation progress.

### Stage Playtest Deck and Leaderboard (`/admin/jams/{slug}/stage`)

Designed for 1080p conference projectors in high-contrast dark mode:

- **One-click game launch:** Selecting any queued entry loads a full-bleed 16:9 sandboxed iframe backed by the game's live URL.
- **On-screen controls strip:** Renders the attendee's submitted `controls` summary (for example, `Arrows: Move · Space: Jump · R: Restart`) directly above the canvas so the host can play immediately.
- **Input and audio controls:** Click-to-boot focus overlay unlocks Web Audio and captures keyboard/gamepad input; `Esc` or the top bar returns focus to stage navigation (`Previous`, `Reset`, `Mute`, `Next`, `Open in New Tab`).
- **Leaderboard reveal:** Dedicated podium view (`Top 3` + full ranked table) hidden during demos and revealed on stage when scoring closes.

### Judge Scoring Rubric (`/admin/jams/{slug}/score`)

Private scoring page opened on a judge's laptop or phone (kept off the projector) with 1 to 5 ratings for *Fun*, *Theme*, *Craft*, and *Presentation* plus an optional comment. Submitting calls `PUT /api/v1/admin/jams/{slug}/entries/{entryId}/score`, which derives `judgeEmail` from the verified IAP identity and upserts `jams/{jamId}/scores/{scoreId}` using deterministic `scoreId = sha256(lower(judgeEmail) + ":" + entryId)`.

### Deferred Beyond v1

To keep Phases 1–3 focused and shippable, the following features are explicitly deferred until after the first live event:
- **Public post-jam showcase page** (v1 keeps the stage deck behind organizer IAP; an unauthenticated read-only showcase endpoint can be added after the first event).
- **Attendee QR voting** (v1 uses organizer/judge rubric scoring only).
- **Custom per-IP / per-token rate limiters** (v1 relies on Cloud Run concurrency caps and join-code gating).
- **Game thumbnails and screenshot capture** (stage queue uses title, team, genre, and controls).

---

## 5. Reconciling Local Plugin v1 with the Hosted Jam Hub

`game-studio` stays an offline-capable local tool by default, with Jam Hub integration enabled only when a workspace opts in.

| Concern | Local Offline Mode (Default) | Connected Jam Mode (Opt-In) |
| :--- | :--- | :--- |
| **Network traffic** | Zero calls to `danicat.dev`. All existing tools (`open_playtest`, `playtest_workspace`, `pixel_process`, `sprite_normalize`) run locally. | Activated only when a workspace binds to a jam via `jam_register`. |
| **Configuration storage** | Existing two-tier `mcp-app-kit/settings` (`global` and `workspace`). | Adds non-secret `jam` block (`hubUrl`, `jamSlug`, `entryId`) in the workspace tier. |
| **Secret storage** | Gemini/Vertex credentials in `${PLUGIN_DATA}/.env` via `mcp-app-kit/auth`. | Per-jam bearer tokens stored in `${PLUGIN_DATA}/jam-tokens.json` (`0600`), never committed to the game repo or echoed in chat. |
| **WASM build pipeline** | `mcp/playtest/builder.go` (`CompileGoWasm`, `ResolveWasmExecJsPath`) + `runner.html`. | `jam_deploy` calls the exact same Go compiler and `wasm_exec.js` resolver with no duplicate build logic. |
| **Playtest Side Pane** | 4-zone layout (Header, Contextual Strip, Canvas/Sprites, Agent Dock). | Phase 4 adds a compact **Jam status pill** (countdown + submission state) in Zone 1 only for jam-bound workspaces. |
| **Offline resilience** | Local builds and skills always work offline. | If room Wi-Fi drops, local Playtest continues working; `jam_docs` and `jam_deploy` fail fast with an exact retry command. |

---

## 6. Phased Implementation Plan and Backlog Cards

Each card is scoped to a single repository and one clear deliverable so cards can be scheduled and verified independently.

```mermaid
flowchart LR
    C1["C1: Hub Scaffold & Auth"] --> C2["C2: Entries & Submission API"]
    C1 --> C3["C3: Embedded Docs API"]
    C2 --> C4["C4: Plugin Register/Status/Docs"]
    C3 --> C4
    C2 --> C5["C5: Plugin Unified jam_deploy"]
    C4 --> C5
    C2 --> C6["C6: Organizer Control Room"]
    C6 --> C7["C7: Stage Deck & Leaderboard"]
    C5 --> C8["C8: Hub-Hosted WASM & Side-Pane Pill"]
    C7 --> C8
```

### Phase 1: Jam Hub Backend (`jam-hub` Go service on Cloud Run)

1. **Card 1 — Jam Hub Service Scaffold, Firestore Schema, and Auth Boundaries**
   - **Scope:** Go 1.26 HTTP service deployed to Cloud Run at `jam.danicat.dev`, Firestore repositories for `jams`, `entries` (with embedded `submission`), and `scores`, Google OIDC/IAP admin middleware, and SHA-256 attendee bearer token middleware.
   - **Dependencies:** None.
   - **Done when:** Service deploys to Cloud Run, `/healthz` passes, admin routes reject unauthenticated calls, and unit tests cover token hashing and auth middleware.

2. **Card 2 — Attendee Registration, Status, and SSRF-Safe Submission API**
   - **Scope:** `POST /api/v1/jams/{slug}/register` (join-code validation, token-authenticated idempotent updates, `409 Conflict` on duplicate handles without a valid bearer token), `GET /api/v1/jams/{slug}/status` (clock, theme, single `announcement`, submission status), `PUT /api/v1/jams/{slug}/entries/me/submission`, and SSRF-safe HTTPS liveness prober for `liveUrl`.
   - **Dependencies:** Card 1.
   - **Done when:** Integration tests verify registration, duplicate-handle `409 Conflict` protection, token-authenticated metadata updates, self-only submission updates, allowlisted URL validation, and health status transitions.

3. **Card 3 — Embedded Workshop Docs API and Starter Content**
   - **Scope:** `//go:embed` Markdown bundle for workshop guides and Ebitengine genre recipes, plus `GET /api/v1/jams/{slug}/docs` (catalog + jam `announcement`) and `GET /api/v1/jams/{slug}/docs/{docSlug}` (full Markdown guide).
   - **Dependencies:** Card 1.
   - **Done when:** List and read endpoints serve embedded guides and surface live jam announcements from Firestore.

### Phase 2: Attendee Plugin Integration (`game-studio`)

4. **Card 4 — Local Jam Client, Token Store, and `jam_register` / `jam_status` / `jam_docs` Tools**
   - **Scope:** Add `mcp/jam/` Go package with typed HTTPS client, `0600` token store in `${PLUGIN_DATA}/jam-tokens.json`, workspace binding in `mcp-app-kit/settings`, and lazy MCP tool registration in `mcp/server.go`.
   - **Dependencies:** Cards 2 and 3.
   - **Done when:** An agent can register, check jam status, and read workshop docs; offline workspaces make zero network calls; and `go test -race ./...` passes.

5. **Card 5 — Automated Cloud Run WASM Bundler and Unified `jam_deploy` Tool**
   - **Scope:** Reuse `playtest.Service.CompileGoWasm` and `ResolveWasmExecJsPath` to stage `game.wasm`, `wasm_exec.js`, click-to-boot `index.html`, and an `nginx:alpine` `Dockerfile` + `nginx.conf`; run `gcloud` pre-flight checks and `gcloud run deploy`; verify `200 OK`; and auto-submit to Jam Hub. Support passing `liveUrl` directly to bypass local build/deploy.
   - **Dependencies:** Cards 2 and 4.
   - **Done when:** `jam_deploy` deploys `examples/playtest-demo` to a live `*.run.app` URL and registers a `healthy` submission; passing `liveUrl` updates metadata directly; and missing `gcloud` auth fails fast with exact recovery steps.

### Phase 3: Organizer Dashboard and Stage Playtest (`jam-hub`)

6. **Card 6 — Organizer Control Room UI with Polling**
   - **Scope:** Admin web UI at `/admin/jams/{slug}` polling `/api/v1/admin/jams/{slug}/snapshot` every 5–10 seconds, with jam lifecycle controls, theme reveal, single announcement editor, live entry/submission table, and batch pre-stage URL health sweep.
   - **Dependencies:** Card 2.
   - **Done when:** New registrations, submissions, and health-check results appear automatically in the admin UI within 10 seconds, and organizers can run a pre-stage health sweep.

7. **Card 7 — Stage Playtest Deck, Judge Scoring Rubric, and Live Leaderboard**
   - **Scope:** Projector-ready `/admin/jams/{slug}/stage` deck with sandboxed 16:9 iframe player, submitted controls strip, keyboard/audio focus handling, reorderable stage queue, separate private judge scoring view (`/admin/jams/{slug}/score`) backed by `PUT /api/v1/admin/jams/{slug}/entries/{entryId}/score` with deterministic `scoreId = sha256(lower(judgeEmail) + ":" + entryId)`, and podium leaderboard reveal aggregated in the admin snapshot.
   - **Dependencies:** Card 6.
   - **Done when:** Organizer can playtest three submitted WASM games back to back on stage with audio working, judges can upsert scores idempotently on separate devices without duplicates, and the ranked leaderboard reveals cleanly.

### Phase 4: Optional Resilience and Polish (Cross-Repo)

8. **Card 8 — Hub-Hosted WASM Fallback and Playtest Side-Pane Jam Pill**
   - **Scope:** Add signed Cloud Storage upload flow and isolated `*.games.jam.danicat.dev` static Cloud Run router for drop-in workshops without attendee GCP billing, plus a compact Zone 1 Jam status pill in `game-studio`'s Playtest Side Pane for jam-bound workspaces.
   - **Dependencies:** Cards 5 and 7.
   - **Done when:** `jam_deploy(target: "hub_hosted")` publishes a playable game in under 10 seconds with origin isolation, and the side pane shows jam countdown/submission state only when a workspace is jam-bound.
