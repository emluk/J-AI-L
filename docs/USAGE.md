# Usage monitoring and cost analytics

J-AI-L records how many tokens your coding agents use and what that usage would cost at API prices. It
collects automatically and keeps everything in a local database. Nothing is sent to an external service, and
no npm packages or third-party monitoring tools are involved.

Open **Usage & Costs** with the chart icon at the top of the sidebar. Each workspace also has a **Usage** tab in
the right panel, and every conversation shows a compact line such as
`Opus 5.5 · 2.4M tokens · $1.82 API equivalent` (click it to open the workspace usage).

## What is collected

Each usage record describes one model request:

- timestamp (UTC), provider, agent and agent version, exact model id
- workspace (id and the name it had then), J-AI-L conversation, the agent's session id, the parent session and
  execution id for subagents
- authentication type (subscription, API key or unknown)
- uncached input, output, cache read and cache write tokens (with the 5-minute / 1-hour TTL split when the agent
  reports it), reasoning tokens (as a subset of output, never added to it)
- the API-equivalent cost, its currency and the pricing version used
- how it was collected (live, session log or import), where the agent ran (J-AI-L container, this computer or
  unknown), the agent installation and the project directory

Values the agent does not report are stored as *unknown* and shown as such; they are never counted as zero.
Prompts, responses, tool output, source code and credentials are never stored. Parsers read only counters and
identifiers from the agents' records.

### Sources

| Source | Agents | How |
|---|---|---|
| Live | Claude Code in J-AI-L conversations | Usage from the stream-json output, one record per API message (subagents included) |
| Agent volumes on the worker | Claude Code; Codex with the `home` auth-volume layout | The worker reads `~/.claude/projects` (and `~/.codex/sessions`, `archived_sessions`) in the agent authentication volumes, including volumes of deleted workspaces |
| Running agent containers | Codex with the default `config` layout | Rollout files in the container's `~/.codex` are read through the container while it exists |
| This computer (opt-in) | Claude Code, Codex CLI | `~/.claude/projects` and `~/.config/claude/projects` (or `CLAUDE_CONFIG_DIR`), `~/.codex/sessions` and `archived_sessions` (or `CODEX_HOME`), plus directories you add |

Session files are read incrementally. For each file J-AI-L remembers the read position, a fingerprint of its
first bytes and, for Codex, the last cumulative counters. Only complete lines are read; a line still being
written is picked up on the next pass. Truncated or replaced files are detected and read again from the start.
Oversized lines (over 8 MiB) and malformed records are counted as invalid and skipped.

Files are checked every 60 seconds by default, using only file sizes and modification times. When a workspace
is deleted or rebuilt, J-AI-L first collects what is still outstanding. Live records are written in batches at
most once per second and never slow down the agent's output.

### Counting each request once

- **Claude Code** writes one line per content block, and every line repeats the message id and its usage. The
  message id (`anthropic:msg:<id>`) is the identity of a record. Repeated copies are reconciled: for each counter
  the larger value wins, because streamed copies can report partial output. They are never added together. The
  live event and the session file share that identity, so they are reconciled too.
- **Codex** reports cumulative session totals. J-AI-L derives each increment from the previous total and ignores
  repeated events with the same total. A drop in the counters (a resumed session in a new process) is treated as
  a new baseline. The record identity is the session id plus the cumulative counters. Codex input includes cached
  input, so uncached input = input − cached. Its output already includes reasoning, so reasoning is shown as a
  subset of output.
- The execution environment is not part of a record's identity. If the same session is visible both on the host
  and in a J-AI-L volume, it is counted once and attributed to the J-AI-L container.
- Deleting records keeps their identities (without any other data), so the same session files do not bring
  them back. Choose *Allow re-import* when deleting if you want them collected again.

### Attribution

Usage from a J-AI-L conversation is attributed through the conversation's session id. Other usage in an agent
volume is attributed to the workspace whose project directory contains the agent's working directory on that
worker. Host usage is never matched to a workspace, even if the names are the same. It is grouped by its project
directory instead. Imported usage that matches nothing appears as *Unassigned*.

Subagent requests keep the parent conversation's session id and are marked as subagent executions, so you can
report them separately. They are counted only once because the parent conversation's end-of-turn summary is
never used as a usage record.

## Historical import

**Usage & Costs → Data → Import historical usage** reads existing records from:

- agents installed on this computer,
- J-AI-L agent volumes and running containers on all connected workers (including volumes left behind by deleted
  workspaces),
- a directory you choose (an agent configuration directory such as `~/.claude`, or a session directory).

Imports never modify the source files. Running an import again only adds what is new. Progress shows files and
imported, duplicate, skipped and invalid records, and an import can be cancelled. Records keep their original
timestamps.

## Host system monitoring

**Settings → Include usage from agents running on the host system** is off by default. When you turn it on, J-AI-L
shows a native confirmation listing the directories it will read. It then imports the history and keeps
monitoring those directories, whether or not any workspace is running. Usage from while J-AI-L was closed is
picked up at the next start, as long as the files still exist. Turning it off stops all host file access
immediately and keeps the history. **Data → Delete host usage** removes it.

Session files do not say whether a subscription or an API key was used, so you choose per agent what host usage
counts as (Settings → Host agents).

The dashboard's **Include host system usage** checkbox only filters the reports; it does not change collection.

## Pricing

Costs are calculated from a local, versioned pricing registry. The shipped defaults cover the current and
recent Claude and OpenAI models (`internal/usage/pricing/default.json`), including:

- 5-minute and 1-hour cache write rates and cache read rates
- prompt-length tiers (for example Claude Haiku 5.5 above 100,000 prompt tokens, OpenAI models above 272K)
- fast mode rates and the 1.1× multiplier for US-only inference

Each entry names its source. Model ids not listed on OpenAI's pricing page (older Codex variants) are priced like
their base model and marked *assumed*.

Under **Usage & Costs → Pricing** you can override prices, add models, import and export a pricing file, and
restore the defaults. Overrides can take effect from a date.

Pricing changes apply to newly collected usage only. Stored costs keep the pricing version they were calculated
with until you choose **Recalculate history**. Models without a price show their cost as *unavailable* and are
listed under Diagnostics. Pricing is never downloaded automatically.

Money is calculated in integer nano-units (no floating point).

### Kinds of cost

- **API-equivalent cost**: what the recorded usage would cost at the configured API rates. For subscription
  users this is hypothetical; it is not what you were charged.
- **Estimated API expenditure**: the API-equivalent cost of usage made with an API key. It is an estimate,
  not a provider invoice: it leaves out taxes, discounts, batch pricing, web search fees and other per-request
  charges.
- **Subscription cost**: the price you configure for a subscription.

## Subscriptions and budgets

Under **Subscriptions**, add a plan with its price, currency, billing interval, cycle start and applicable agents.
For the current or previous billing period, J-AI-L shows:

- the hypothetical API expenditure and the subscription price
- the savings or extra cost, and the usage-to-price ratio
- the break-even date (actual, or projected at the current rate)
- the average per day and the projection for the whole period

Included API credits are tracked only against API-key usage. When currencies differ, no exchange rate is applied
and no ratio is shown. A warning appears when the data may be incomplete: unpriced records, an unknown
authentication type, incomplete sessions, or collection that started mid-period.

**Budgets** watch estimated API expenditure, API-equivalent usage or tokens for a calendar month or a
subscription's billing period. A budget can be limited to one provider, agent, workspace or environment.
Notification thresholds (default 50, 80 and 100 %) each notify once per period, inside J-AI-L only. Budgets
never stop or interrupt an agent, and a local estimate cannot prevent charges by the provider.

## Data management

- **Export:** records or aggregated reports (by day, week, month, workspace, conversation, session, project,
  agent, model, …) as CSV or JSON. Unknown values are left empty. Values that a spreadsheet would treat as
  formulas are neutralized.
- **Delete:** all history, a date range, a workspace or an agent, or host usage, each after a native
  confirmation.
- **Retention:** optional; the default keeps everything.
- **Backup and restore:** a consistent copy of the usage database.

The usage database is `usage.db` in the application data directory (on Linux `~/.config/agent-workspace/`),
separate from the application database and from all containers and volumes. Deleting a workspace, its container
or its volumes does not delete its usage history.

## Diagnostics

**Usage & Costs → Diagnostics** shows, for each source:

- its status (active, historical import only, partially supported, collection error, disabled, not detected)
- the last successful collection
- processed, duplicate, skipped and invalid counts
- open (partially written) files and the earliest record

It also lists unpriced models, sessions whose usage may be incomplete (failed agents, unreadable records) and
the known limitations. It never shows conversation content.

## Limitations

- Only usage found in local agent records is included. Usage on other computers, in the web or mobile apps, by
  unmonitored agents or in deleted session files is missing. The totals are not your provider account's usage.
- Claude Code session files do not record the authentication type.
- Codex has no structured live output in J-AI-L. Its usage comes from rollout files, and inside a container with
  the default `config` layout only while that container exists (J-AI-L collects before deleting it).
- Agent log formats are not stable interfaces. Unknown formats show up as invalid records and as *partially
  supported* in Diagnostics rather than being guessed.
- Daily charts use the time zone of the computer running J-AI-L.

## Adding another agent

Implement `agentlog.Adapter` (`internal/usage/agentlog`): which files belong to the agent, a cheap line prefilter,
and a parser that turns lines into `protocol.UsageRecord`s. Then add it to `agentlog.Adapters`, and its default
locations to `agentlog.Discover`. Storage, pricing, deduplication, reports and the dashboard work without
changes.
