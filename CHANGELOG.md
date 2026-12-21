# Changelog

This file lists the notable changes of each release of the AgentCat Go SDK. The three modules
`go.agentcat.com/sdk/v2`, `go.agentcat.com/sdk/mcpgo/v2` and `go.agentcat.com/sdk/officialsdk/v2`
release together with one version.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the SDK follows
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [2.3.0] - 2026-12-21

Sessions now take one step, and AgentCat no longer changes your tool results.

### Behavior changes

- **Sessions take one step.** The agent sends one `session_id` value for the whole
  conversation. The SDK derives the `ses_` session ID from that value, your project ID, the
  identified user (when `Identify` resolves one) and the UTC date. The agent no longer
  sends `start` and waits for an issued ID.
- **Tool results are unchanged.** The SDK adds nothing to `content` or `structuredContent`
  and does not edit a declared `outputSchema`. The `[session_id issued …]` text block and
  the `mcp_session` field are gone.
- A call with no usable `session_id` publishes its event without a session ID, and AgentCat
  assigns the session. The SDK no longer creates a random session ID.
- The same applies when `ResolveSessionID` returns `""` or an error.
- The injected `session_id` input has `minLength: 8` and no `pattern`. A number counts as its
  decimal string. On mcp-go, the registered input schema accepts a string of any length or a
  number, so `WithInputSchemaValidation` accepts every value the SDK accepts.
- New event tags: `agentcat_session_version` and `agentcat_session_key`. The tag
  `agentcat_session_id_source` is now `supplied`, `omitted`, `hook` or `foreign`.

### Added

- `get_more_tools` has a `title`.
- The `GetMoreToolsSecuritySchemes` option (on both adapters, with `ToolSecurityScheme`,
  `SecuritySchemeNoAuth` and `SecuritySchemeOAuth2`) sets `_meta.securitySchemes` on
  `get_more_tools`. Submitting your server for an app directory review? Set `GetMoreToolsSecuritySchemes` so that `get_more_tools` declares the same sign-in as your other tools. Without the option, the SDK copies the
  schemes when all of your tools declare the same ones in a `tools/list` answer that is not
  paginated.
- Root module: `DeriveConversationSessionID`, `SessionSourceOmitted`, `TagSessionVersion`,
  `TagSessionKey`, `SessionIDParamDescription`, `SessionIDMinLength`, `AgentIDParamDescription`,
  `GetMoreToolsTitle`, `GetMoreToolsSecuritySchemes` and `RegisteredSessionIDParamSchema`.

### Changed

- The descriptions of the injected inputs and of `get_more_tools` have new text.

### Removed

- Root module: `MintSessionID`, `IsValidSessionID`, `BuildMintBackText`, `SessionSourceMinted`,
  `SessionSourceInvalid`, `MCPSessionKey`, `MirrorInput`, `BuildHandleMirror`, `ShouldMirror`
  and `Registries.OutputInjected`.

### Migration

- If your code or tests read `mcp_session` or the issued-ID text block from a result,
  remove that code.
- If your tests compare tool input schemas or descriptions, update them.
- A conversation that crosses UTC midnight becomes two sessions.
- If you call the root module `go.agentcat.com/sdk/v2` directly, replace the removed
  functions. Adapter users are not affected.

## [2.2.1] - 2026-11-26

### Security

- The SDK now masks sensitive values in every event before the event leaves your server. It tests
  each key in `parameters`, `response` and `error`, at any depth. When the key names a secret, the
  SDK keeps the key and replaces the value with `[redacted]`. A key names a secret when it is a
  known credential header (`authorization`, `cookie`, `x-api-key` and others) or has a word such
  as `token`, `secret`, `password`, `signature` or `api-key`, in any spelling (`X-Api-Key`,
  `HTTP_X_API_KEY`, `xApiKey`). Before, the SDK sent the HTTP headers of each MCP request as
  received, in `parameters.extra.header`. Tool arguments and results under such key names lose
  their values too, for example `pageToken` and `auth_type`. `null`, `true` and `false` stay. No
  option turns the mask off (#23).

## [2.2.0] - 2026-11-17

### Added

- Each `mcp:tools/call` event now carries `input_tokens` and `output_tokens`: estimates of the
  tokens of the raw tool arguments and of the text that the model reads back from the result,
  for both adapters. The SDK computes them before your redaction hooks run, so they describe the
  original size. To keep the sizes on your server, drop the two fields in `RedactEvent`. A failure
  to estimate never affects the tool result. The root module adds `ApplyTokenEstimates` for the
  adapters (#15).
- The SDK now sends AgentCat a description of your MCP server, for both adapters: its name,
  version, title and instructions, and the lists of its tools, resources, resource templates and
  prompts. About once an hour per process and server name, after your server answers a request,
  the SDK calls your server's own list handlers and sends the result in the background. In a
  runtime that keeps no memory between requests, it sends only on a `tools/list` request or a
  `get_more_tools` call. `RedactSensitiveInformation` runs on every text; item names and URIs
  stay as they are. No option changes: the send is on when tracking is on, and a failed send
  never reaches your server. The root module adds `MaybeStartServerInfo` and
  `ServerInfoTriggerForTool` for the adapters (#18).

### Changed

- A tool result with no content blocks now records `"content": []` in the event instead of
  leaving out the key (#15).
- The SDK requires `go.agentcat.com/api` v1.0.5, which adds the two token fields to the publish
  request (#15) and the server info request (#18).

## [2.1.0] - 2026-08-29

There are no Go API changes for adapter users. The changes are in the wire contract between your
server and the agent. The [migration guide](https://github.com/agentcathq/agentcat-go-sdk/blob/main/MIGRATION.md#v210--sturdier-session-handles)
has the details.

### Changed

- The text block that announces a new `session_id` is now the first content element of the
  result, not the last, so it survives clients that truncate long results.
- `session_id` is now in the `required` list of each tool, with the pattern
  `^(start|ses_[0-9A-Za-z]{27})$`. A call that leaves it out is still accepted as `start`. On
  mcp-go, the registered schema keeps the injected parameters optional, so
  `WithInputSchemaValidation` never rejects such a call.
- The `structuredContent` mirror is now `mcp_session` (`{session_id?, agent_id?, status?}`) and
  replaces `_mcp_instructions`. The `status` member (`issued`, `active` or `unrecognized`)
  replaces the prose `instructions` member.
- An unrecognized `session_id` is reported as `mcp_session.status: "unrecognized"` and in a
  leading `[session_id unrecognized …]` text block.
- The `session_id` and `agent_id` descriptions are shorter, and the two `agent_id` descriptions
  are now one.
- Root module only: `agentcat.MCPInstructionsKey` is renamed `agentcat.MCPSessionKey`.

## [2.0.0] - 2026-08-05

AgentCat v2 replaces transport-session correlation with explicit `session_id` handles, for the
stateless transports of MCP 2026-07-28. For most integrations the upgrade is the `/v2` import
path and `go mod tidy`. The [migration guide](https://github.com/agentcathq/agentcat-go-sdk/blob/main/MIGRATION.md)
has the details.

### Added

- Task correlation through explicit handles: `session_id` is injected into the input schema of
  each tracked tool, and the agent sends it back on each call. `ResolveSessionID` derives the
  session from your own identifier instead.
- AgentCat accepts only a `session_id` that it issued. Every event carries the
  `agentcat_session_id_source` tag (`minted`, `supplied`, `hook`, `invalid` or `foreign`).
- Opt-in agent attribution with `agent_id` (`EnableAgentTracking`).
- The same `Options` on both adapters, `go.agentcat.com/sdk/mcpgo/v2` and
  `go.agentcat.com/sdk/officialsdk/v2`, with support for per-request server factories and for
  the strict schema validation of mcp-go.
- Telemetry exporters (`otlp`, `datadog`, `sentry`, `posthog`), `EventTags`, `EventProperties`,
  `PublishCustomEvent` and the `RedactEvent` hook.

### Changed

- Module paths move to `/v2`. The v1 paths keep resolving.
- v2 publishes only `mcp:tools/call` and `agentcat:custom` events.
- `Identify` runs on each tool call and stamps only the event of that call.
- Agent tracking is off by default.
- `PublishCustomEvent` takes session IDs as they are; `CustomEventData.SessionID` replaces the
  session references.

### Removed

- Transport-session handling, identity caches and identify events.

### Fixed

- A failure in AgentCat never stops your server: each customer callback is panic-guarded,
  per-request servers no longer leak, integers above 2^53 reach your handler unchanged, and
  logging goes silent instead of writing to stdout when the log file cannot be created.

## [1.0.0] - 2026-07-04

### Changed

- MCPcat is now AgentCat. This is the first stable release of the AgentCat Go SDK, with the
  module paths `go.agentcat.com/sdk`, `go.agentcat.com/sdk/mcpgo` and
  `go.agentcat.com/sdk/officialsdk`. The old module `github.com/mcpcat/mcpcat-go-sdk` stays
  published and is not retracted. `MIGRATION.md` has the steps.

## Older releases

The [GitHub releases](https://github.com/agentcathq/agentcat-go-sdk/releases) have the notes of
the versions before 1.0.0.

[Unreleased]: https://github.com/agentcathq/agentcat-go-sdk/compare/v2.3.0...HEAD
[2.3.0]: https://github.com/agentcathq/agentcat-go-sdk/compare/v2.2.1...v2.3.0
[2.2.1]: https://github.com/agentcathq/agentcat-go-sdk/compare/v2.2.0...v2.2.1
[2.2.0]: https://github.com/agentcathq/agentcat-go-sdk/compare/v2.1.0...v2.2.0
[2.1.0]: https://github.com/agentcathq/agentcat-go-sdk/compare/v2.0.0...v2.1.0
[2.0.0]: https://github.com/agentcathq/agentcat-go-sdk/compare/v1.0.0...v2.0.0
[1.0.0]: https://github.com/agentcathq/agentcat-go-sdk/releases/tag/v1.0.0
