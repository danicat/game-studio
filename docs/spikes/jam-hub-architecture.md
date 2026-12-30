# Gemini Game Jam Cloud Hub and Stage Playtest Platform

**Verdict: Build the Jam Hub as a dedicated Go service on Cloud Run at `jam.danicat.dev` backed by Firestore and Cloud Storage, and connect attendee coding agents through the existing local `game-studio` MCP server over HTTPS.**

This architecture keeps `danicat.dev` (static Hugo on GitHub Pages) clean, runs at near-zero idle cost between events, preserves 100% offline local development in `game-studio`, and gives organizers a projector-ready stage dashboard with one-click playtesting and live scoring.

> [!NOTE]
> **Verified baseline vs. GDD-0009:** `GDD-0009` is not committed in this repository or sibling local checkouts. Reconciliation in Section 5 is anchored directly to the verified `game-studio` v0.12.0 codebase (`mcp/server.go`, `mcp/playtest/builder.go`, `mcp/playtest/runner_http.go`, `mcp-app-kit` two-tier settings and auth store) and the local workshop pattern from past mini game jams.

---

## 1. System Architecture

The platform splits responsibilities across two runtimes:

1. **Attendee machine (`game-studio` local MCP server):** Compiles Go/Ebitengine games to WebAssembly, runs local Playtest DVR, executes `gcloud run deploy`, stores per-jam credentials on disk, and proxies Jam Hub calls over HTTPS.
2. **Hosted Jam Hub (`jam.danicat.dev` on Cloud Run):** Stores jam state, attendees, workshop docs, submissions, and votes in Firestore; probes submitted URLs for liveness; and serves the Organizer Control Room and Stage Playtest web app with real-time Server-Sent Events (SSE).

```mermaid
flowchart LR
    Agent["Attendee Coding Agent"] --> LocalMCP["game-studio MCP Server (Local Go)"]
    LocalMCP --> LocalBuild["Go WASM Compiler + Local Playtest"]
    LocalMCP -->|"gcloud run deploy"| AttendeeCR["Attendee Cloud Run Service (*.run.app)"]
    LocalMCP -->|"HTTPS JSON + Bearer Token"| JamHub["Jam Hub on Cloud Run (jam.danicat.dev)"]
    JamHub --> Firestore["Firestore (Jams, Attendees, Submissions, Scores, Docs)"]
    JamHub --> GCS["Cloud Storage (Thumbnails, Optional Hosted WASM)"]
    JamHub -->|"Health Probe (HEAD/GET)"| AttendeeCR
    Organizer["Organizer Browser / Stage Projector"] -->|"Google OIDC / IAP + SSE"| JamHub
    Organizer -->|"Sandboxed Playtest Iframe"| AttendeeCR
```

### Key Architectural Decisions

| Decision | Chosen Approach | Trade-Off and Rationale |
| :--- | :--- | :--- |
| **Domain** | `jam.danicat.dev` (with redirect from `danicat.dev/jam`) | Matches `skills.danicat.dev` and `plugins.danicat.dev`. Keeps dynamic Cloud Run traffic decoupled from the static GitHub Pages blog. |
| **Runtime** | Single Go 1.26 binary on Cloud Run | Shares language, tooling, and `modelcontextprotocol/go-sdk` conventions with `game-studio`. Scales to zero between jams ($0 idle); set `min-instances=1` during live events to avoid cold starts. |
| **Database** | Firestore (Native mode) + Cloud Storage | Serverless pricing, atomic transactions for registration and voting, and no VPC or Cloud SQL idle cost. Cloud Storage holds thumbnails and optional Hub-hosted WASM bundles. |
| **MCP Topology** | Local `game-studio` MCP server calling Hub HTTPS API | Attendees install one plugin. Compilation, file access, and `gcloud` must run locally anyway. Keeps offline mode working cleanly without remote MCP handshake failures. |
| **Realtime UI** | Server-Sent Events (SSE) from Cloud Run | Unidirectional push (submission updates, health checks, leaderboard changes) over standard HTTPS without WebSocket proxy complexity. |

### Data Model (Firestore Collections)

- **`jams/{jamId}`**: `slug`, `title`, `theme`, `status` (`draft | registration | active | voting | closed`), `joinCodeHash`, `startsAt`, `endsAt`, `votingMode` (`organizer | attendee | hybrid`), `deployModes` (`cloud_run`, `hub_hosted`), `publicShowcase` (bool), `createdAt`.
- **`jams/{jamId}/attendees/{attendeeId}`**: `displayName`, `handle`, `teamName`, `tokenHash` (SHA-256 of per-jam bearer token), `registeredAt`, `lastSeenAt`, `status` (`registered | submitted | disqualified`). Avoid storing personal emails unless explicitly required.
- **`jams/{jamId}/submissions/{submissionId}`**: `attendeeId`, `teamName`, `title`, `pitch`, `genre`, `controls`, `liveUrl`, `deployTarget` (`cloud_run | hub_hosted`), `repoUrl`, `thumbnailUrl`, `wasmSha256`, `wasmBytes`, `healthStatus` (`pending | healthy | unreachable`), `lastHealthCheckAt`, `stageOrder`, `demoed` (bool), `submittedAt`, `updatedAt`.
- **`jams/{jamId}/scores/{scoreId}`**: `submissionId`, `voterId`, `voterRole` (`organizer | attendee`), `criteria` (`fun`, `theme`, `craft`, `presentation`, each 1 to 5), `total`, `comment`, `updatedAt`.
- **`jams/{jamId}/content/{docSlug}`**: `title`, `category` (`guide | recipe | rule | announcement`), `genre`, `version`, `etag`, `bodyMarkdown`, `pinned` (bool), `updatedAt`.

### Authentication and Security Boundary

Three distinct principals interact with `jam.danicat.dev`:

1. **Organizer (Admin):** Authenticated via Google OIDC / Identity-Aware Proxy (IAP) restricted to an explicit allowlist of organizer emails. Admin endpoints under `/admin/*` and `/api/v1/admin/*` reject any request without a verified organizer identity.
2. **Attendee Agent (MCP Client):** Registers using the room's **Join Code** announced at kickoff. The Hub returns a scoped, opaque per-jam bearer token (`jam_tok_<32-bytes>`) and stores only its SHA-256 hash. The local `game-studio` server writes the token to `${PLUGIN_DATA}/jam-tokens.json` (mode `0600`) and never prints it into MCP tool responses or chat history. Token scopes are limited to `jam:read`, `content:read`, `submission:write:self`, and `vote:write:self`.
3. **Public Stage Viewer:** Read-only access to the active showcase and leaderboard once the organizer enables `publicShowcase`.

**Abuse and isolation guardrails:**
- **Rate limiting:** Per-IP limits on `/register` and per-token limits on `/submissions` and `/votes`.
- **SSRF-safe URL validation:** `liveUrl` must use `https://`, match an allowlisted host suffix (`*.run.app`, `*.a.run.app`, or `*.games.jam.danicat.dev`), and resolve to a public IP before the Hub runs a 5-second `HEAD`/`GET` liveness check.
- **Origin isolation for live playtests:** Attendee games run on separate origins (`*.run.app` or `<submissionId>.games.jam.danicat.dev`) inside a sandboxed iframe (`sandbox="allow-scripts allow-pointer-lock"`), preventing attendee JavaScript from accessing organizer cookies or IAP sessions on `jam.danicat.dev`.

---

## 2. Attendee MCP Contract: Registration and On-Demand Content

Add five model-callable MCP tools to `game-studio` (all lazy-loaded in `mcp_config.json` so non-jam users pay zero prompt overhead).

| Tool | Purpose | Key Inputs | Key Outputs (Non-Secret) |
| :--- | :--- | :--- | :--- |
| `jam_register` | Join an active jam and bind the current workspace | `jamSlug`, `joinCode`, `displayName`, `handle`, `teamName`, `hubUrl` (optional) | `jamTitle`, `theme`, `status`, `endsAt`, `attendeeId`, `workspaceBound` |
| `jam_status` | Check jam clock, theme, announcements, and submission health | `workspace` (optional) | `remainingMinutes`, `status`, `pinnedAnnouncement`, `submissionStatus`, `liveUrl` |
| `jam_docs` | Browse and read workshop guides, genre recipes, and live updates | `action` (`list \| read`), `slug`, `category`, `page` | Catalog list or paginated Markdown (~6 KB per page) with `etag` and `stale` flag |
| `jam_deploy` | Compile WASM, deploy to Cloud Run (or Hub fallback), and auto-submit | `workspace`, `pkg`, `title`, `pitch`, `genre`, `controls`, `gcpProject`, `region`, `target` | `liveUrl`, `healthStatus`, `wasmBytes`, `deployDurationMs`, `submissionId` |
| `jam_submit` | Register or update a submission for an already-deployed URL | `workspace`, `title`, `pitch`, `genre`, `controls`, `liveUrl`, `repoUrl` | `submissionId`, `healthStatus`, `updatedAt` |

### End-to-End Registration Flow

1. Organizer announces the Jam Slug and Join Code on stage (for example, `gophercon-2026` and `GOPHER42`).
2. Attendee tells their agent: *"Register me for gophercon-2026 as @alex with join code GOPHER42."*
3. Agent calls `jam_register`. The local `game-studio` server posts `{joinCode, displayName, handle, teamName}` to `POST /api/v1/jams/{slug}/register`.
4. Hub validates the join code and registration window, creates the attendee record, and returns `{attendeeId, token, jam}`.
5. `game-studio` saves `token` in `${PLUGIN_DATA}/jam-tokens.json`, saves the non-secret binding (`hubUrl`, `jamSlug`, `attendeeId`) in the workspace tier of `mcp-app-kit/settings`, and returns the jam title, theme, and deadline to the agent. Re-running `jam_register` is idempotent and updates team metadata without invalidating an existing submission.

### On-Demand Workshop Content (`jam_docs`)

Workshop guides, Ebitengine genre recipes (platformer, bullet-heaven, top-down RPG, puzzle), and live organizer updates are served on demand instead of being dumped into system prompts:

- **Progressive disclosure:** `jam_docs(action: "list")` returns a compact index of slugs, categories, and one-line summaries. The agent fetches only the specific recipe or rule page it needs via `jam_docs(action: "read", slug: "recipe-bullet-heaven", page: 1)`.
- **ETag caching for conference Wi-Fi:** Each document carries a versioned `ETag`. The local `game-studio` server caches responses under `${PLUGIN_DATA}/jam-cache/{jamSlug}/` and sends `If-None-Match` on subsequent reads. If room Wi-Fi drops, `jam_docs` returns the cached Markdown with `stale: true` and an explicit notice.
- **Content authoring:** Organizers seed content from a Git repository (`content/*.md` with YAML frontmatter) via an admin sync command and can post live pinned announcements directly from the dashboard.

---

## 3. Automated Cloud Run Deployment and Submission

`jam_deploy` turns a local Go/Ebitengine workspace into a live, playable URL registered on the Jam Hub in one agent call.

### Primary Path: Attendee Cloud Run Deployment (`target: "cloud_run"`)

1. **Compile and validate locally:** Reuse `playtest.Service.CompileGoWasm` (`GOOS=js GOARCH=wasm go build`) and `ResolveWasmExecJsPath`. If compilation fails, return structured compiler diagnostics immediately (matching `playtest_workspace` status 422 behavior).
2. **Stage a minimal static container bundle** in a temporary directory inside `${PLUGIN_DATA}/deploy-staging/{buildId}/`:
   - `game.wasm` (compiled binary)
   - `wasm_exec.js` (exact version matched to the local Go toolchain)
   - `index.html` (responsive 16:9 click-to-boot shell with Web Audio unlock overlay, loading progress bar, and optional mobile touch pad)
   - `Dockerfile` + tiny static Go/Nginx server serving `application/wasm` with gzip compression and `Cache-Control: public, max-age=300`
3. **Pre-flight check:** Verify `gcloud` is installed, authenticated (`gcloud auth list`), and has a configured project (or accept `gcpProject` / `region` inputs). Fail fast with exact recovery commands if unconfigured.
4. **Deploy to Cloud Run:** Execute:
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
5. **Verify and submit:** Parse `status.url` from the JSON output, verify `200 OK`, and call `PUT /api/v1/jams/{slug}/submissions/me` with `title`, `pitch`, `genre`, `controls`, `liveUrl`, `wasmSha256`, and `wasmBytes`. The Hub runs its own SSRF-safe health probe and marks the submission `healthy` on the organizer dashboard.

### Fallback Path: Hub-Hosted WASM (`target: "hub_hosted"`)

> [!WARNING]
> **Conference Wi-Fi and billing risk:** In 90-minute community workshops, attendees without pre-configured GCP billing accounts or behind congested hotel Wi-Fi often stall during `gcloud` container builds (60 to 120 seconds per deploy).

To guarantee every attendee can demo on stage, the organizer can enable a **Hub-Hosted WASM** fallback per jam:
- `jam_deploy` compiles locally, requests a short-lived signed GCS upload URL from `jam.danicat.dev` (capped at 25 MB compressed), uploads the static bundle (`game.wasm`, `wasm_exec.js`, `index.html`), and submits automatically in under 5 seconds.
- A lightweight static Cloud Run router serves each bundle from an isolated subdomain (`https://<submissionId>.games.jam.danicat.dev`) so games remain origin-isolated from `jam.danicat.dev`.

---

## 4. Organizer Admin Dashboard and Stage Playtest Platform

The Jam Hub web app exposes two focused surfaces, both receiving real-time updates over SSE (`/api/v1/jams/{slug}/events`).

### Organizer Control Room (`/admin/jams/{slug}`)

- **Jam lifecycle bar:** One-click transitions (`Registration -> Active -> Voting -> Closed`), theme reveal toggle, live countdown timer, and an announcement box that pushes pinned updates straight to attendee agents via `jam_status` and `jam_docs`.
- **Attendee and submission table:** Live rows showing Handle/Team, Status (`Registered`, `Submitted`, `Healthy`, `Unreachable`), Game Title, Deploy Target, WASM Size, and Last Updated. Filter toggles isolate `Ready for Stage` vs. `Missing Submission`.
- **Pre-stage health sweep:** One button re-probes every submitted `liveUrl` before presentations begin so broken links or cold Cloud Run instances are caught and warmed up ahead of time.
- **Stage queue:** Reorderable playlist of healthy submissions with a `Demoed` toggle to track progress during live presentations.

### Stage Playtest Deck and Leaderboard (`/stage/{slug}`)

Designed for 1080p conference projectors in high-contrast dark mode:

- **One-click game launch:** Selecting any queued entry opens a full-bleed 16:9 sandboxed iframe backed by the game's live URL.
- **On-screen controls strip:** Renders the attendee's submitted `controls` summary (for example, `Arrows: Move · Space: Jump · R: Restart`) right above the canvas so the host can play immediately without guessing keys.
- **Input and audio controls:** Click-to-boot focus overlay unlocks Web Audio and captures keyboard/gamepad input; `Esc` or the top bar returns focus to stage navigation (`Previous`, `Reset`, `Mute`, `Next`, `Open in New Tab`).
- **Scoring and voting:**
  - **Organizer/Judge rubric:** Collapsible private scoring drawer (kept off the projector screen via a separate `/admin/jams/{slug}/score` mobile/laptop view) with 1 to 5 ratings for *Fun*, *Theme*, *Craft*, and *Presentation*.
  - **Optional attendee voting:** Enabled when `votingMode` is `attendee` or `hybrid`. Attendees vote once via QR code or a `jam_vote` MCP call; self-voting is blocked by `attendeeId`.
- **Leaderboard reveal:** Dedicated podium view (`Top 3` + full ranked table) hidden during demos and revealed on stage when voting closes.

---

## 5. Reconciling Local Plugin v1 with the Hosted Jam Hub

`game-studio` must remain a zero-friction, offline-capable local tool first, with Jam Hub features layered cleanly on top.

| Concern | Local Offline Mode (Default) | Connected Jam Mode (Opt-In) |
| :--- | :--- | :--- |
| **Network traffic** | Zero calls to `danicat.dev`. All existing tools (`open_playtest`, `playtest_workspace`, `pixel_process`, `sprite_normalize`) run locally. | Activated only when a workspace binds to a jam via `jam_register`. |
| **Configuration storage** | Existing two-tier `mcp-app-kit/settings` (`global` and `workspace`). | Adds non-secret `jam` block (`hubUrl`, `jamSlug`, `attendeeId`, `submissionId`) in workspace tier. |
| **Secret storage** | Gemini/Vertex credentials in `${PLUGIN_DATA}/.env` via `mcp-app-kit/auth`. | Per-jam bearer tokens stored in `${PLUGIN_DATA}/jam-tokens.json` (`0600`), never committed to the game repo or echoed in chat. |
| **WASM build pipeline** | `mcp/playtest/builder.go` (`CompileGoWasm`, `ResolveWasmExecJsPath`) + `runner.html`. | `jam_deploy` calls the exact same Go compiler and `wasm_exec.js` resolver; no duplicate build logic. |
| **Playtest Side Pane** | 4-zone layout (Header, Contextual Strip, Canvas/Sprites, Agent Dock). | Shows a compact **Jam status pill** (countdown + submission state) in Zone 1 only when the bound workspace has an active jam session. |
| **Failure behavior** | Local builds and skills always work offline. | If Wi-Fi drops, local Playtest and cached `jam_docs` continue working; `jam_deploy`/`jam_submit` fail fast with an exact retry step. |

---

## 6. Phased Implementation Plan and Backlog Cards

Each card is scoped to a single repository and one clear deliverable so cards can be scheduled and verified independently.

```mermaid
flowchart LR
    C1["C1: Hub Scaffold & Auth"] --> C2["C2: Registration & Submission API"]
    C1 --> C3["C3: On-Demand Content API"]
    C2 --> C4["C4: Plugin Jam Tools (Register/Status/Docs)"]
    C3 --> C4
    C2 --> C5["C5: Plugin Cloud Run Deploy & Submit"]
    C4 --> C5
    C2 --> C6["C6: Organizer Control Room & SSE"]
    C3 --> C6
    C6 --> C7["C7: Stage Playtest Deck & Leaderboard"]
    C5 --> C8["C8: Hub-Hosted WASM Fallback & Side-Pane Pill"]
    C7 --> C8
```

### Phase 1: Jam Hub Backend (`danicat/jam-hub` or new `jam-hub/` service)

1. **Card 1 — Jam Hub Service Scaffold, Firestore Schema, and Auth Boundaries**
   - **Scope:** Go 1.26 HTTP service deployed to Cloud Run at `jam.danicat.dev`, Firestore repositories for `jams`, `attendees`, `submissions`, `scores`, and `content`, Google OIDC/IAP admin middleware, and SHA-256 attendee bearer token middleware.
   - **Dependencies:** None.
   - **Done when:** Service deploys to Cloud Run, `/healthz` passes, admin routes reject unauthenticated calls, and unit tests cover token hashing and auth middleware.

2. **Card 2 — Attendee Registration, Status, and Submission API**
   - **Scope:** `POST /api/v1/jams/{slug}/register` (join-code validation, idempotent re-register), `GET /api/v1/jams/{slug}/status`, `PUT /api/v1/jams/{slug}/submissions/me`, per-IP/per-token rate limiting, and SSRF-safe HTTPS liveness prober for `liveUrl`.
   - **Dependencies:** Card 1.
   - **Done when:** Integration tests verify registration, self-only submission updates, allowlisted URL validation, and health status transitions.

3. **Card 3 — On-Demand Workshop Content API with ETag Caching**
   - **Scope:** `GET /api/v1/jams/{slug}/content` (catalog list) and `GET /api/v1/jams/{slug}/content/{docSlug}` (paginated Markdown with `ETag`/`If-None-Match` 304 support), plus admin endpoints to seed Markdown docs from Git and post pinned announcements.
   - **Dependencies:** Card 1.
   - **Done when:** Content list/read endpoints return paginated Markdown and `304 Not Modified` on matching ETags; pinned announcements surface in `/status`.

### Phase 2: Attendee Plugin Integration (`game-studio`)

4. **Card 4 — Local Jam Client, Token Store, and `jam_register` / `jam_status` / `jam_docs` Tools**
   - **Scope:** Add `mcp/jam/` Go package with typed HTTPS client, `0600` token store in `${PLUGIN_DATA}/jam-tokens.json`, workspace binding in `mcp-app-kit/settings`, ETag disk cache in `${PLUGIN_DATA}/jam-cache/`, and lazy MCP tool registration in `mcp/server.go`.
   - **Dependencies:** Cards 2 and 3.
   - **Done when:** An agent can register, check jam status, and read workshop docs online and from cache offline, while offline-only workspaces make zero network calls and `go test -race ./...` passes.

5. **Card 5 — Automated Cloud Run WASM Bundler and `jam_deploy` / `jam_submit` Tools**
   - **Scope:** Reuse `playtest.Service.CompileGoWasm` and `ResolveWasmExecJsPath` to stage `game.wasm`, `wasm_exec.js`, click-to-boot `index.html`, and static `Dockerfile`; invoke `gcloud run deploy`; verify `200 OK`; and auto-submit to Jam Hub. Include standalone `jam_submit` for pre-deployed URLs.
   - **Dependencies:** Cards 2 and 4.
   - **Done when:** Running `jam_deploy` on `examples/playtest-demo` produces a live `*.run.app` URL and registers a `healthy` submission on the Jam Hub; missing `gcloud` auth fails fast with actionable instructions.

### Phase 3: Organizer Dashboard and Stage Playtest (`jam-hub`)

6. **Card 6 — Organizer Control Room and Real-Time SSE Feed**
   - **Scope:** Admin web UI at `/admin/jams/{slug}` with jam lifecycle controls, theme reveal, announcement broadcaster, live attendee/submission matrix, batch pre-stage URL health sweep, and SSE event stream.
   - **Dependencies:** Cards 2 and 3.
   - **Done when:** New registrations, submissions, and health-check results appear in the admin UI within 2 seconds without page refresh.

7. **Card 7 — Stage Playtest Deck, Scoring Rubric, and Live Leaderboard**
   - **Scope:** Projector-ready `/stage/{slug}` deck with sandboxed 16:9 iframe player, submitted controls cheat-sheet, keyboard/audio focus handling, reorderable stage queue, separate judge scoring view (`/admin/jams/{slug}/score`), optional attendee voting, and podium leaderboard reveal.
   - **Dependencies:** Card 6.
   - **Done when:** Organizer can playtest three submitted WASM games back to back on stage with audio working, score them privately, and reveal the ranked leaderboard.

### Phase 4: Resilience and Polish (Cross-Repo)

8. **Card 8 — Hub-Hosted WASM Fallback and Playtest Side-Pane Jam Pill**
   - **Scope:** Add signed GCS upload flow and isolated `*.games.jam.danicat.dev` static router on the Hub for workshops without attendee GCP billing, plus a compact Zone 1 Jam status pill in `game-studio`'s Playtest Side Pane when a workspace is jam-bound.
   - **Dependencies:** Cards 5 and 7.
   - **Done when:** `jam_deploy(target: "hub_hosted")` publishes a playable game in under 10 seconds with origin isolation, and the side pane shows jam countdown/submission state only for jam-bound workspaces.
