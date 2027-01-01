<p align="center">
  <img src="web/src/v2/assets/niuma-mark.svg" alt="Super Niuma's original bull-horse mascot" width="112">
</p>

<h1 align="center">Super Niuma</h1>

<p align="center"><strong>Your super workhorse. Let AI do the grind. Go live your life.</strong></p>
<p align="center">
  An open-source, desktop-first agent workspace: conversations for exploration, work orders for delivery, plus an Android phone agent in development.<br>
  Delegate the task. Keep control of the scope, progress, and acceptance evidence.
</p>

<p align="center">
  <a href="#quick-start">Get started</a> ·
  <a href="#how-it-works">How it works</a> ·
  <a href="#phone-agent">Phone agent</a> ·
  <a href="docs/usage/super-niuma.md">Super guide</a> ·
  <a href="#project-status">Project status</a> ·
  <a href="CONTRIBUTING.md">Contribute</a> ·
  <a href="README.md">简体中文</a>
</p>

<p align="center">
  <a href="https://github.com/konglong87/super-niuma/actions/workflows/ci.yml"><img src="https://github.com/konglong87/super-niuma/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue" alt="Apache-2.0"></a>
  <img src="https://img.shields.io/badge/status-Developer%20Preview-orange" alt="Developer Preview">
</p>

> **Developer Preview, not a promise of unattended delivery.** The core control plane is implemented, with automated tests and real Desktop interaction evidence. Unified acceptance across a real model and external channels has **not** passed. Start with a small task, explicit permissions, and an inspectable artifact.

<p align="center">
  <img src="docs/images/desktop-home.png" alt="Actual Super Niuma Desktop in Chinese: the light home page with only a title, three task chips and the composer, which has an inline model picker; Super work and Team workflows entries on the left" width="1000">
</p>
<p align="center"><em>A real macOS Desktop capture, not a mockup. <a href="docs/deployment/2026-11-03-super-niuma-ui-acceptance.md">Read the acceptance record</a>.</em></p>

## Don't just ask whether it can work. Know where the work stands.

A chat window is useful for discussion. Delivery also needs ownership, permissions, budgets, failure handling, and evidence. Super Niuma brings those concerns into one desktop workspace:

| What you need | What Super Niuma provides |
| --- | --- |
| Less switching between tools | **One Desktop, two entry points**: keep ordinary conversations and add a separate Super work-order workspace without rewriting the original Session lifecycle |
| No model call for every routine message | **Rule-first routing**: supported channel commands pass identity, scope, deduplication and deterministic rules without an LLM call |
| Actual division of work, not agents chatting forever | **Multiple workers + bounded subtask DAGs**: dependency-driven execution, parallel reads, and workspace-level write exclusion |
| A record that survives interruptions | **Durable task queues and an event bus**: leases, idempotency, cursors, retries and dead letters; ambiguous external effects are not blindly retried |
| Evidence beyond “I'm done” | **Independent file verification**: reread artifacts, check current-attempt write receipts and SHA-256, then apply configured structured assertions |
| Automation without losing control | **Explicit authorization**: workspace roots, file paths, token/time budgets, delivery targets and stop controls are bounded |

**In short: conversations help you explore; Super work orders help you organize traceable, inspectable delivery.**

## One desktop, two ways to work

| Entry | Best for | Current boundary |
| --- | --- | --- |
| **New session** | Reading and changing code, debugging, handling files, exploring ideas; retained tools, Skills and MCP capabilities | The existing Session and permission model |
| **Super Niuma** | Work with a defined objective, workspace and acceptance rules; tasks that need assignments, budgets, progress and evidence | Separate Super state; workers currently use authorized file reads/writes, not the ordinary session's shell, MCP or Computer Use capabilities |

**A useful first experiment:** clarify a task in an ordinary session, then use a scoped Super profile to produce a small JSON artifact or delivery note with explicit assertions. “High quality” or “fully correct” is not an executable acceptance rule; translate essential requirements into checks or review them yourself.

## Local model gateway: one set of models for every agent

Turn it on under Settings → Models → Gateway, and Claude Code, Codex, OpenCode, Cursor and other agents on this computer can use the models you set up in Niuma:

- **Never stuck**: your primary model and fallback chain form a route group that moves to the next route on rate limits, errors or timeouts, before any output; copy it into a custom group to drag the order and switch members off.
- **Three APIs**: OpenAI Chat Completions, Responses, and the Anthropic Messages API that Claude Code uses; the settings page offers ready-to-copy setup.
- **Visible**: Observability → Gateway traffic shows who answered each request and why it was rerouted; Observability → Usage shows token trends and the allowance providers report through their own APIs.
- **One-click free models**: providers that offer official sign-in to apps (OpenRouter today) hand over a key after you authorize in the browser; no other client is imitated.

## Web search: ten services, and the next one takes over

Under Settings → Connections → Web search, every search service is a card you can turn on, test, give a key and put in order:

- **Automatic fallback**: when a service is rate limited, unreachable or finds nothing, the next one answers; results say which service replied.
- **Works without keys**: Bing China is the default; Exa, AnySearch, Parallel, Keenable, Firecrawl and Tavily have keyless allowances, while Bocha, Zhipu and a self-hosted SearXNG need your own setup.
- **Page reading is a choice too**: hand it to a service you pick; local and private addresses are always read on this computer.

<a id="phone-agent"></a>
## Phone agent (Android, developer preview)

Hand a task to the agent on your phone, such as “delete the 7:00 AM alarm”. It reads the screen and taps through an accessibility service, acting only inside the apps you list for that task. The Go core is built into the app with gomobile; Kotlin only reads the screen and handles the overlay, notifications and key storage.

<p align="center">
  <img src="mobile/android/build/validation/20261117/m1-notify/approval-notification.png" alt="Emulator capture: the approval notification and overlay card before deleting an alarm" width="300">
</p>
<p align="center"><em>A real emulator capture: before deleting the alarm, the notification and the overlay card both wait for you.</em></p>

- **Acts only in apps you allow.** Other apps, including the notification shade and Super Niuma itself, are named to the model but their content stays hidden. It never types into password or verification-code fields.
- **Risky steps ask first.** Sending, paying, deleting, installing, calling, posting, transferring or submitting waits for “Allow once” or “Deny” on the overlay card or a system notification; no answer within 60 seconds counts as a denial. The lock screen hides what the step is, and on Android 12+ allowing it there requires unlocking.
- **The screen is the evidence.** Set text that should appear when the task is done; the task counts as verified only when it does.
- **Failures are explicit.** Transient model service errors get bounded retries; taps, deletions and other actions with an uncertain outcome are reported, never repeated. Turning the screen reader off interrupts the task and reminds you to turn it back on.
- **Keys stay on the phone.** The model endpoint must be https, and the key is encrypted with a non-exportable Android Keystore key.

Status: on November 17, 2026 a full acceptance run with a real model on an Android 14 emulator [passed all 35 checks](mobile/android/build/validation/20261117/m1-notify/result.txt). It has not been verified on a physical phone yet, and there is no installer. See the [phone README](mobile/README.md) (Chinese) to build and use it, and the [phone plan](docs/plans/2026-11-17-mobile-agent.md) (Chinese) for design and open items.

<a id="quick-start"></a>
## Get started: Desktop first

### 1. Build from source on macOS

Install Go 1.26+, Node.js/npm (see [`web/.nvmrc`](web/.nvmrc)), Wails v2.10.2, and Xcode Command Line Tools. The pinned release toolchain is in [`.tool-versions`](.tool-versions). This repository has no official installer release yet; older project binaries are not Super Niuma builds.

```bash
git clone https://github.com/konglong87/super-niuma.git
cd super-niuma
npm --prefix web ci --legacy-peer-deps
go install github.com/wailsapp/wails/v2/cmd/wails@v2.10.2
export PATH="$(go env GOPATH)/bin:$PATH"
wails doctor
GOSUMDB=sum.golang.org bash scripts/build-desktop-v2.sh
open desktop-v2/build/bin/niuma.app
```

The bundle is currently still named `niuma.app`. Open **Super Niuma** in its sidebar. Platform prerequisites, Windows build instructions and limitations are in the [Desktop guide](desktop-v2/README.md). Super's native acceptance currently covers macOS; Windows file execution remains unavailable.

### 2. Walk through your first work order

1. **Configure a model service — free models work.** Click **Get a free model** on first launch, or open Desktop model settings. The top of the page lists seven OpenAI-compatible services with free tiers (Zhipu GLM, SiliconFlow, ModelScope, Google AI Studio, Groq, OpenRouter, NVIDIA NIM), each card showing how the free tier works, its requirements (card, identity verification, region) and usage terms. Use **Open sign-up page** to get your own key from the official site, paste it, then **Verify and use**: Desktop sends one real chat with a tool-calling probe and saves on success. If a primary model already exists, the new provider joins the fallback chain, which switches over on exhausted quota or rate limits.
   - Model access is not bundled and no shared keys ship with Desktop; free tiers come from each provider, under its own terms.
   - The catalog is a built-in snapshot sourced from [free-AI-free-token](https://github.com/konglong87/free-AI-free-token); items marked *unverified* have not been tested end to end. Google AI Studio is not available in mainland China.
   - You can still enter any provider, endpoint and credentials by hand. Never paste credentials into Super platform JSON or commit them to Git.

   <img src="docs/images/free-models-en.png" alt="Free model cards at the top of model settings: recommended model, free plan, requirements, tool-calling support, sign-up and verify buttons" width="900">
2. **Record the objective and acceptance criteria.** Intake alone makes **no model call, creates no session, and grants no filesystem access**.
3. **Configure a scoped execution profile.** Edit the disabled example: workspace, configured model, node dependencies, read/write paths, budgets and structured verification rules.
4. **Review and approve the grant.** Select the order and profile, then inspect the frozen authorization summary. Only explicitly preauthorized `auto_approve` profiles start automatically.
5. **Inspect progress and evidence.** Check node states, budgets, verification and delivery receipts. Investigate `needs_attention` before retrying.

See the [Super guide](docs/usage/super-niuma.md) for details. Begin with a disposable workspace, a small budget and a local Desktop delivery target. Most detailed guides are currently in Chinese; documentation and translation contributions are welcome.

To split work among several bots, turn on the bot team: tasks are assigned to bots by rules or a model, reviewed, and can use skills, scheduled routines, memory and handoffs. See the [Bot team guide](docs/usage/super-bot-team.md) (Chinese).

<p align="center">
  <img src="docs/images/desktop-bot-team.png" alt="Actual Super Niuma Desktop in Chinese: the team page in Super work, with one row of status filter chips at the top, compact pending rows with inline actions below it, and roster cards showing each bot's role, status and current task" width="900">
</p>
<p align="center"><em>The team roster: each bot's role, status and current task (demo data).</em></p>

<details>
<summary><strong>Looking for CLI or Web debugging?</strong></summary>

The traditional CLI is retained:

```bash
go run ./cmd/niuma --help
```

`go run ./cmd/super-niuma` is a loopback **intake-only** HTTP helper. It does not start workers and is not a second product homepage. Do not expose it directly to the public internet. For ordinary conversations, WebUI and configuration, see [Getting started](docs/getting-started.md).

</details>

<a id="how-it-works"></a>
## Separate receiving work, doing work, and checking work

```mermaid
flowchart TB
    Desktop[Desktop orders and approval] --> Control[Authorization and budgets / durable queue]
    Router[Feishu and signed Webhook / rule-first Router] --> Control
    Control --> Workers[Workers / bounded subtask DAG]
    Workers --> Verify[Independent file verification]
    Verify --> Outbox[Delivery outbox / authorized targets]
    Control -. state .-> Bus[Durable event bus / progress and audit]
    Verify -. evidence .-> Bus
    Outbox -. receipts .-> Bus
```

- **The router routes; it does not acquire authority from a prompt.** Identity and permissions come from trusted adapters and configuration. Supported commands use deterministic fast paths; unsupported requests require clarification.
- **Workers execute; they do not certify their own success.** Each attempt has a fresh context and shares the root budget. The control plane bounds concurrency, dependencies and path capabilities.
- **The verifier checks evidence, not confidence.** Passing configured assertions does not prove every natural-language requirement or every software test passed.
- **The queue and bus have different jobs.** The queue schedules work; the bus records notifications and progress. Neither is an unbounded LLM conversation loop.

Built with **Go · Wails · React/TypeScript · SQLite**. Super is currently a single-machine durable control plane, not a claim of cross-machine high availability. File-access protections are not a full OS sandbox. See the [reviewed architecture](docs/architecture/2026-11-03-super-niuma-control-plane.md).

<a id="project-status"></a>
## Project status: implementation is not acceptance

| Capability | Current status |
| --- | --- |
| Desktop entries, work orders, configuration, approval and cancellation | Implemented; real app interactions, restart readback and screenshots recorded |
| Router, multiple workers/subtask DAGs, budgets and durable bus | Implemented; automated, concurrency and SQLite recovery tests |
| Independent file verification, outbox and scope isolation | Implemented; code tests do not replace live integration acceptance |
| Desktop, Feishu and signed Webhook adapters | Implemented; real external-account and recipient acceptance remains incomplete |
| Autonomous delivery with a real model | **Not accepted yet**: the bounded November 3, 2026 recheck received provider HTTP 429 and stopped instead of retrying in a loop; bounded retries have been added since, but desktop work orders have not been rechecked |
| Retries for transient model request failures | Implemented and on by default for desktop Super and phone tasks; classified as not processed / possibly processed / permanent; phone acceptance with injected 429/500 passed |
| Android phone agent | All 35 end-to-end checks passed on an emulator with a real model (approvals, notifications, reminders, scope refusals, a killed process); **not yet verified on a physical phone**, no installer |
| One order across native UI, a real model and external channels | **Not accepted yet**; this remains a delivery gate |
| Local model gateway | Implemented; Claude Code 2.1.348 completed a real tool call through it, and never-stuck rerouted on a real 400 (2026-12-16) |
| One-click free models | OpenRouter official OAuth PKCE verified with a real account; other providers still use sign-up and paste a key |
| Web search services | Live searches passed on Bing, Exa, AnySearch, Keenable and Firecrawl; keyless Tavily and Parallel calls were rate limited (429); Bocha, Zhipu and SearXNG have mock tests only (2026-12-30) |
| Desktop UI details | The Computer Use launcher can be dragged and hidden (turn it back on or reset its position in Settings); all on/off settings use capsule switches |
| Official signing and installer distribution | No release yet; use the source-built developer preview |

Read the [UI and regression evidence](docs/deployment/2026-11-03-super-niuma-ui-acceptance.md), [model recheck](docs/deployment/2026-11-03-super-niuma-model-recheck.md), and [delivery ledger](docs/plans/2026-11-03-super-niuma-platform-delivery.md). Mocks, unit tests and “adapter started” are not presented as successful real-world delivery.

## Local-first, with explicit external boundaries

- Super work orders and control state live separately in `~/.super-niuma`. Model routes default to `~/.niuma/settings.json`. Super does not reuse the original Session database.
- Only authorized execution calls a model. Check whether your inputs and artifacts may be sent to the configured service.
- Cross-channel delivery uses explicitly approved targets and defaults to safe status summaries, not source code or another channel's raw content.
- Unknown model usage or external effects remain visible and require inspection; they are not silently refunded, resent or labeled successful.
- The model gateway listens on `127.0.0.1` only and every request needs the gateway key; traffic records keep metadata only (no prompts or answers) for 30 days.
- Web search sends your query to the services you turn on; page reading through an external service sends it the page address.
- Retained Computer Use is a **macOS single-display Developer Preview**. A second physical display and formal signing remain outside the accepted scope. Super does not currently initiate Computer Use.

Read [Security](SECURITY.md), the [Super guide](docs/usage/super-niuma.md), and [Computer Use scope](docs/usage/computer-use.md) before running an agent.

## Help turn a hard-working mascot into a dependable teammate

Try it with **a concrete task and an inspectable result**. You do not need to change the runtime to help:

- [Share first-run feedback](https://github.com/konglong87/super-niuma/issues/new/choose): what was unclear, where you got stuck, and what you expected.
- Contribute a sanitized model-compatibility, channel-integration or recovery case with reproduction steps. Leave out credentials and real user data.
- Improve documentation, translations, accessibility, interactions or tests. Read [Contributing](CONTRIBUTING.md) and keep each PR focused.

If this direction resonates, **Star** the project to help others discover it, or **Watch** for updates. A reproducible issue or an honest acceptance record is just as valuable.

<details>
<summary><strong>More documentation and provenance</strong></summary>

- [Super guide](docs/usage/super-niuma.md) · [Architecture](docs/architecture/2026-11-03-super-niuma-control-plane.md) · [Delivery ledger](docs/plans/2026-11-03-super-niuma-platform-delivery.md)
- [Ordinary-session setup](docs/getting-started.md) · [Use cases](docs/use-cases.md) · [Configuration](docs/configuration.md)
- [WebUI](docs/usage/webui.md) · [Traditional Feishu integration](docs/usage/feishu.md) · [Desktop personalization](docs/usage/desktop-personalization.md)
- [Phone README](mobile/README.md) · [Phone plan and progress](docs/plans/2026-11-17-mobile-agent.md)
- [Contributing](CONTRIBUTING.md) · [Code of conduct](CODE_OF_CONDUCT.md) · [Changelog](CHANGELOG.md)

Super Niuma is an independent public successor built from a Niuma source snapshot, preserving the traditional Session implementation. Niuma's upstream lineage is go-e2e. Exact source baselines and Apache-2.0 licensing are recorded in [UPSTREAM.md](UPSTREAM.md) and [LICENSE](LICENSE); upstream attribution does not imply endorsement.

Niuma's original bull-horse mascot captures the idea: **work hard, show evidence, and hand off when a boundary is reached.**

</details>
