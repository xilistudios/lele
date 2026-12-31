# Client Channel API Documentation

The native client channel provides a local REST + WebSocket API for the built-in web UI and other desktop/local clients.

It is centered around:

- PIN-based pairing
- bearer-token auth
- session-scoped chat operations
- local file upload support
- real-time streaming over WebSocket
- RESTful resource-oriented URL patterns

## CLI Commands

Manage the native client channel from the CLI:

```bash
lele client pin
lele client pin --device "My Desktop"
lele client list
lele client pending
lele client remove <client_id>
lele client status
```

## Configuration

Add or adjust the `channels.native` block in `~/.lele/config.json`:

```json
{
  "channels": {
    "native": {
      "enabled": true,
      "host": "127.0.0.1",
      "port": 18793,
      "token_expiry_days": 30,
      "pin_expiry_minutes": 5,
      "max_clients": 5,
      "cors_origins": [
        "http://localhost",
        "http://localhost:3005",
        "http://127.0.0.1:3005",
        "tauri://localhost",
        "https://tauri.localhost"
      ],
      "session_expiry_days": 30,
      "max_upload_size_mb": 50,
      "upload_ttl_hours": 24,
      "rate_limit": {
        "enabled": true,
        "pin_per_minute": 10,
        "pair_per_minute": 5,
        "refresh_per_minute": 20,
        "api_per_minute": 600,
        "ws_messages_per_minute": 600
      }
    }
  }
}
```

The bind address is `gateway.host` (default `127.0.0.1`), **not**
`channels.native.host`: a LAN client can only reach the API when `gateway.host`
(or `server.host`) names a non-loopback address such as `0.0.0.0`, and a config
that never named a host now stays on loopback (the default used to be
`0.0.0.0`; see `docs/channel-setup.md` for the migration note).

## Auth Flow

### 1. Generate a PIN

CLI:

```bash
lele client pin --device "My Desktop"
```

REST:

```http
GET /api/v1/auth/pin?device_name=My%20Desktop
```

Example response:

```json
{
  "pin": "123456",
  "expires": "2026-04-05T12:05:00Z"
}
```

### 2. Pair With The PIN

```http
POST /api/v1/auth/pair
Content-Type: application/json

{
  "pin": "123456",
  "device_name": "My Desktop"
}
```

Response (201 Created):

```json
{
  "token": "a1b2c3...",
  "refresh_token": "d4e5f6...",
  "expires": "2026-05-05T12:00:00Z",
  "client_id": "client-uuid"
}
```

### 3. Refresh A Token

```http
POST /api/v1/auth/refresh
Content-Type: application/json

{
  "refresh_token": "d4e5f6..."
}
```

Response (200 OK):

```json
{
  "token": "a1b2c3...",
  "refresh_token": "e7f8a9...",
  "expires": "2026-05-05T12:00:00Z"
}
```

Refresh tokens are **single-use**: a successful call rotates the token, so the
previous value is invalid from that moment on. Store the returned
`refresh_token` and use it for the next renewal.

Errors:

| Status | `code` | Meaning | Client should |
| --- | --- | --- | --- |
| 400 | `refresh_error` | Token unknown, expired, revoked, or already rotated | End the session and re-authenticate |
| 400 | `body_invalid` | Malformed request body | Fix the request; the credential is untouched |
| 429 | `rate_limit_exceeded` | Too many auth requests from this IP (only reachable while rate limiting is enabled) | Back off using `Retry-After`; **keep the session** |

Only `refresh_error` proves the credential is dead. A 429 is answered by the
limiter *before* the handler runs, so the refresh token has not been consumed
and remains valid — clearing the session on a 429 turns a momentary slowdown
into a sign-out.  With rate limiting explicitly disabled
(`channels.native.rate_limit.enabled: false`) no 429 is produced at all.

### Rate Limits

Rate limiting is **enabled by default**.  Turn it off with
`channels.native.rate_limit.enabled: false` (config file, WebUI, or the
`LELE_CHANNELS_NATIVE_RATE_LIMIT_*` env vars listed in
`docs/config-reference.md`).  While enabled, auth endpoints are limited per
source IP, each with its own budget:

| Endpoint | Default limit | Rationale |
| --- | --- | --- |
| `GET /api/v1/auth/pin` | 10 / min | Requires a token; bounds PIN thrashing that would evict another device's pending PIN |
| `POST /api/v1/auth/pair` | 5 / min | Bruteforceable 6-digit PIN |
| `POST /api/v1/auth/refresh` | 20 / min | Background renewal; must never be reachable in normal use |
| Other API endpoints | 600 / min | General traffic |
| WebSocket messages | 600 / min | Per-source WS frame budget |

Individual rates can be overridden via `pin_per_minute`, `pair_per_minute`,
`refresh_per_minute`, `api_per_minute`, and `ws_messages_per_minute` inside
the `rate_limit` block (see the config sample above).  Setting a field to `0`
or omitting it means "use the built-in default" listed in the table; negative
values are rejected by validation.

Renewal deliberately does **not** share the pairing bucket.  Pairing retries
(typo'd PIN, several devices) can legitimately burst, and mixing that with the
quiet, automatic renewal call lets ordinary use trip a limit whose only
recovery is signing out.

When rate limiting is enabled, every 429 carries a `Retry-After` header with
the seconds remaining in the window.

**Security note:** a PIN is burned after five rejected attempts (wrong device
name or a full client list), and every pairing failure answers the same
`invalid PIN` body, so the endpoint does not confirm whether a PIN exists.
That budget is per PIN: with rate limiting disabled, a blind search over the
million possible PINs is unthrottled again, which is why it is on by default —
leave it on for any machine reachable from an untrusted network, and prefer
keeping `gateway.host` on loopback.

### 4. Check Auth Status

```http
GET /api/v1/auth/status
Authorization: Bearer <token>
```

If the header is missing or invalid, the endpoint returns `valid: false` instead of failing hard.

## REST API

All endpoints below require `Authorization: Bearer <token>` unless stated otherwise.

### API Conventions

- URLs follow RESTful resource-oriented patterns with path parameters (e.g., `/api/v1/chat/sessions/{sessionKey}/model`)
- HTTP methods are specific per route (`GET`, `POST`, `PUT`, `PATCH`, `DELETE`)
- Responses use proper HTTP status codes (200 OK, 201 Created, 422 Unprocessable Entity for validation)
- Errors return a structured `APIError` payload:
  ```json
  {
    "code": "error_code",
    "message": "Human-readable description"
  }
  ```
- List endpoints support pagination via `?offset=0&limit=50` query params

### Chat

#### Send Message

```http
POST /api/v1/chat/send
Content-Type: application/json

{
  "content": "Hello",
  "attachments": ["/home/user/.lele/tmp/uploads/file.pdf"],
  "session_key": "native:client-id:1712339123",
  "agent_id": "main"
}
```

Response (201 Created):

```json
{
  "message_id": "uuid",
  "session_key": "native:client-id:1712339123"
}
```

If `session_key` is omitted, the default session is `native:<client_id>`.

#### Send Message With REST Streaming

```http
POST /api/v1/chat/send/stream
Accept: text/event-stream
Content-Type: application/json

{
  "content": "Hello",
  "attachments": ["/home/user/.lele/tmp/uploads/file.pdf"],
  "session_key": "native:client-id:1712339123",
  "agent_id": "main"
}
```

The response is an SSE stream. Each event uses the same event names and payloads as the WebSocket API, beginning with `message.ack`:

```text
event: message.ack
data: {"message_id":"uuid","session_key":"native:client-id:1712339123"}

event: message.stream
data: {"message_id":"uuid","session_key":"native:client-id:1712339123","chunk":"partial","done":false}

event: message.complete
data: {"message_id":"uuid","session_key":"native:client-id:1712339123","content":"Complete response text"}
```

Example:

```bash
curl -N \
  -H "Authorization: Bearer <token>" \
  -H "Accept: text/event-stream" \
  -H "Content-Type: application/json" \
  -d '{"content":"Hello","session_key":"native:client-id:1712339123","agent_id":"main"}' \
  http://127.0.0.1:18793/api/v1/chat/send/stream
```

Initial provider support is OpenAI-compatible chat completions streaming (`stream: true`). Non-streaming providers still return the final response through the same SSE event sequence.

#### Get History

```http
GET /api/v1/chat/sessions/{sessionKey}/history?offset=0&limit=50

GET /api/v1/chat/sessions/{sessionKey}/history/{subagentId}
```

Returned messages may include `user`, `assistant`, and `tool` roles. Pagination is supported via `offset` and `limit` query parameters.

#### List Sessions

```http
GET /api/v1/chat/sessions?offset=0&limit=50
```

Response items include:

- `key`
- `name`
- `created`
- `updated`
- `message_count`

#### Create Session

```http
POST /api/v1/chat/sessions
Content-Type: application/json

{
  "session_key": "native:client-id:1712339123"
}
```

Response (201 Created).

The session key must belong to the authenticated client namespace.

#### Get Session

```http
GET /api/v1/chat/sessions/{sessionKey}
```

Returns session metadata (session_key, agent_id, model, name, think_level, folder).

#### Delete Session

```http
DELETE /api/v1/chat/sessions/{sessionKey}
```

Removes the session mapping from the client and clears the conversation history.

#### Clear Session History

```http
POST /api/v1/chat/sessions/{sessionKey}/clear
```

Clears the conversation history without deleting the session.

#### Session Sub-resources

Session properties are accessed via sub-resource paths:

| Method | Path | Behavior |
| --- | --- | --- |
| `GET` | `/api/v1/chat/sessions/{key}/model` | Get current model and available models |
| `PATCH` | `/api/v1/chat/sessions/{key}/model` | Set the current session model |
| `GET` | `/api/v1/chat/sessions/{key}/agent` | Get the current session agent |
| `PATCH` | `/api/v1/chat/sessions/{key}/agent` | Set the current session agent |
| `GET` | `/api/v1/chat/sessions/{key}/thinking` | Get thinking level |
| `PATCH` | `/api/v1/chat/sessions/{key}/thinking` | Set thinking level (off, low, medium, high, xhigh, max) |
| `GET` | `/api/v1/chat/sessions/{key}/name` | Read the session name |
| `PATCH` | `/api/v1/chat/sessions/{key}/name` | Update the session name |
| `GET` | `/api/v1/chat/sessions/{key}/context` | Get context token usage |
| `GET` | `/api/v1/chat/sessions/{key}/summary` | Return session summary |
| `POST` | `/api/v1/chat/sessions/{key}/compact` | Compact the session |

#### Agent Control

Operator endpoints backing `lele agent list|stop|feedback|ask`. All of them require
`Authorization: Bearer <token>`, serve any session to any paired client (`403 session_forbidden`
only for a caller the AuthManager no longer knows) and answer with the shared error envelope
`{"code": "...", "message": "...", "error": "..."}` (the human-readable text is
repeated in `message` and `error`).

##### List Active Sessions

```http
GET /api/v1/chat/active
```

Returns the sessions that are processing or that still have live subagent tasks
(`running`, `pending`, `needs_context`), newest activity first. Sessions the
caller cannot access are omitted from the list rather than rejected.

Response (200 OK):

```json
{
  "sessions": [
    {
      "session_key": "native:client-1:1712339123",
      "name": "Refactor the tool loop",
      "agent_id": "coder",
      "model": "anthropic:claude-sonnet-4-5",
      "processing": true,
      "updated": "2026-11-22T10:14:03.512Z",
      "subagents": [
        {
          "task_id": "subagent-3",
          "session_key": "native:client-1:1712339123:subagent-3",
          "label": "Audit pkg/agent",
          "agent_id": "coder",
          "status": "running",
          "summary": "",
          "created": 1716748800000,
          "updated": 1716748810000,
          "iterations": 2
        }
      ]
    }
  ]
}
```

| Field | Type | Description |
| --- | --- | --- |
| `sessions` | array | Active sessions; `[]` when none (or when no agent loop is attached) |
| `sessions[].session_key` | string | Resolved session key |
| `sessions[].name` | string | Session name (may be empty) |
| `sessions[].agent_id` | string | Agent bound to the session |
| `sessions[].model` | string | Session model override (empty = provider default) |
| `sessions[].processing` | bool | `true` while a turn holds the session semaphore |
| `sessions[].updated` | string | Last update time (RFC 3339) |
| `sessions[].subagents` | array | Only `running`, `pending` and `needs_context` tasks |

##### Stop A Session Or Turn

```http
POST /api/v1/chat/sessions/{sessionKey}/stop
Content-Type: application/json

{"scope": "session"}
```

The body is optional; an empty body (or an empty `scope`) defaults to `session`.

- `session` — stops the whole tree: the running turn, every subagent task,
  active group-chat turns and background execs of the session.
- `turn` — interrupts only the current turn; detached work keeps running.

Response (200 OK):

```json
{"result": "⏹️ Agente detenido."}
```

`result` is the human-readable text produced by the agent loop, so it varies
with what was stopped (subagents, groups, background processes and a paused goal
loop are appended). The handler also broadcasts a `cancel.ack` event on the
session's WebSocket subscribers with `{"status": "cancelled", "session_key": "...", "scope": "..."}`.

Errors: `400 body_invalid` (malformed JSON), `400 scope_invalid`
(`invalid cancel scope: <value>`), `403 session_forbidden`.

##### Session Feedback

```http
POST /api/v1/chat/sessions/{sessionKey}/feedback
Content-Type: application/json

{"content": "focus on the failing test first"}
```

Response (200 OK):

```json
{"delivery": "injected"}
```

- `injected` — the session was mid-turn; the text is queued into the running
  turn and reaches the next LLM call as a user message carrying a
  `[System: feedback] ` prefix.
- `queued` — the session was idle; the text is published as an inbound `cli`
  message and processed on the next turn.

Errors: `400 body_invalid`, `400 content_missing` (`feedback content is required`),
`500 feedback_failed`, `403 session_forbidden`.

##### Ask About A Session

```http
POST /api/v1/chat/sessions/{sessionKey}/ask
Content-Type: application/json

{"question": "where did the build fail?"}
```

Read-only Q&A over the `btw` side channel: a transient, tool-less LLM call
(`max_tokens: 1024`, `temperature: 0.3`) grounded in the last 40 history
messages (user/assistant truncated to 1500 chars, tool to 500) and a live status
block (processing flag, agent, model, token counts, active subagents). It never
appends to, saves or interrupts the session and does not take the session
semaphore, so it works while the session is mid-turn. `session.compaction_model`
answers the question when configured.

The observer must never be able to execute commands. When the selected provider
(the session provider, or the one resolved from `session.compaction_model`) is a
CLI-subprocess provider (`codex-cli`), the ask falls back to the configured
default **API** provider and its model; if no API provider is configured it
fails with `502 ask_failed` and
`ask is not available with CLI-subprocess providers; configure an API provider`.
A provider-construction failure for the selected model also errors instead of
silently answering through the session provider.

Response (200 OK):

```json
{"answer": "The build failed in pkg/agent because ...", "session_key": "native:client-1:1712339123"}
```

`session_key` echoes the requested key. The answer is also published,
best-effort, on the message bus as channel `btw`, event `btw.answer`
(`Metadata: {session_key, question}`).

Errors: `400 body_invalid`, `400 question_missing`, `403 session_forbidden`,
`404 session_not_found` (`session <key> not found or has no history`),
`502 ask_failed` (provider error or empty answer).

##### Stop A Subagent Task

```http
POST /api/v1/chat/sessions/{sessionKey}/subagents/{taskID}/stop
```

`sessionKey` is the **parent** session key the task was spawned from — the
`session_key` of the entry in `GET /api/v1/chat/active`, never the synthetic
`{parent}:{taskID}` key of the subagent line. Task ids are allocated per
session, so the same `taskID` can be live in several sessions; the request only
matches the task owned by `sessionKey`.

Response (200 OK):

```json
{"stopped": true}
```

Errors (checked in this order): `400 subagent_id_invalid` when `taskID` is longer
than 64 characters or does not match `^subagent-\d+$`, `403 session_forbidden`,
`404 subagent_not_found` (`subagent task not found: <id>`). A task id that
exists in another session — or in another agent's task manager — answers the
same `404 subagent_not_found`, so the response never reveals whether the id
exists elsewhere.

##### Subagent Feedback

```http
POST /api/v1/chat/sessions/{sessionKey}/subagents/{taskID}/feedback
Content-Type: application/json

{"content": "return the diff, not the full file"}
```

`sessionKey` is the **parent** session key, as for the stop endpoint. Requesting
a task that belongs to another session returns `404 subagent_not_found` and
leaves that task untouched, including a `needs_context` task that would
otherwise have been resumed.

Response (200 OK):

```json
{"delivery": "queued"}
```

- `queued` — the task is `running` or `pending`, and the text is always delivered.
  - `running`: delivered as a user message with a `[System: feedback] ` prefix
    between iterations, before the first provider request, and at the
    final-answer boundary. Feedback accepted before the task completes always
    reaches a provider request; the completion claim is serialized with
    acceptance, so either the feedback is delivered and the task keeps running,
    or a later `feedback` call is rejected with `409 subagent_not_active`.
  - `pending`: appended to the task guidance and included in the initial
    messages when the task starts, under the
    `Additional guidance from the parent agent/user:` prefix.
  Delivered feedback stays in the task guidance, so an automatic retry or a
  `needs_context` continuation replays it.
- `continued` — the task was in `needs_context` and is resumed with the text as
  new guidance.

Errors: `400 subagent_id_invalid`, `403 session_forbidden`, `400 body_invalid`,
`400 content_missing`, `404 subagent_not_found`, `409 subagent_not_active`
(`subagent task <id> is not active (status: <status>)`),
`500 feedback_failed`.

#### Local CLI Admin Client (`cli-local`)

`lele agent list|stop|feedback|ask` authenticates with the dedicated
`cli-local` client instead of a paired device token:

- Registration (`AuthManager.RegisterLocalCLIClient`) mints a fresh token and
  refresh token and stores a client record with `client_id: "cli-local"`,
  `device_name: "Lele CLI"`, a 10-year expiry and `session_keys: ["cli-local"]`.
- It requires the shared SQLite client store (`SetStore`); without it
  registration fails with `client store not initialized`.
- Re-registering overwrites the existing record, so the previous `cli-local`
  token stops validating immediately (rotation on every mint). If persisting the
  store fails, the previous record is restored in memory.
- Trust model: minting the token requires write access to the local data
  directory (the same trust domain as the desktop token and the config secrets),
  so `validateSessionOwnership` accepts a `cli-local` client for **any** session
  key — including `cli:*` and `tui:*` sessions that a freshly paired device
  client cannot touch (those keys are kind `chat` and therefore not
  installation-scoped).
- The CLI caches the token at `<lele-dir>/cli-token.json` (mode `0600`,
  `{"token": "..."}`) and re-mints it automatically when the file is missing or
  the gateway answers `401`.

### File Uploads

```http
POST /api/v1/files/upload
Content-Type: multipart/form-data
```

Send one or more files using the `files` field.

Example:

```bash
curl -X POST \
  -H "Authorization: Bearer <token>" \
  -F "files=@/path/to/document.pdf" \
  -F "files=@/path/to/image.png" \
  http://127.0.0.1:18793/api/v1/files/upload
```

Response:

```json
{
  "files": [
    {
      "id": "a1b2c3d4",
      "path": "/home/user/.lele/tmp/uploads/a1b2c3d4_document.pdf",
      "name": "document.pdf",
      "mime_type": "application/pdf",
      "size": 1024
    }
  ]
}
```

Current behavior:

- default max upload size: `50MB`
- files are stored under `~/.lele/tmp/uploads/`
- cleanup runs based on `upload_ttl_hours`
- uploaded file paths can be passed to chat as `attachments`

### Agents

#### List Agents

```http
GET /api/v1/agents
```

#### Get Agent Info

```http
GET /api/v1/agents/{agentId}
```

#### Get Agent Status

```http
GET /api/v1/agents/{agentId}/status
```

#### Get Agent Files

```http
GET /api/v1/agents/{agentId}/files
```

#### Save Agent File

```http
PUT /api/v1/agents/{agentId}/files/{fileName}
Content-Type: application/json

{
  "content": "file contents..."
}
```

### Config

#### Get Editable Config Document

```http
GET /api/v1/config
```

The config document is the editable view of `config.json`. Every secret-typed
field (`channels.telegram.token`, `channels.feishu.*`, `channels.discord.token`,
`channels.qq.*`, `channels.dingtalk.*`, `channels.slack.*`, `channels.line.*`,
`channels.onebot.access_token`, `providers.<name>.api_key`,
`tools.web.brave.api_key`, `tools.web.perplexity.api_key`) is a **write-only**
object, never a plain string:

```json
"token": { "mode": "literal", "value": "", "has_value": true, "has_env_var": false }
```

| `mode` | meaning | payload |
| --- | --- | --- |
| `literal` | the value is stored verbatim in `config.json` | `value` (empty on read — see below), `has_value` |
| `env` | the file holds `{{ENV_NAME}}` / `{{ENV_NAME:default}}` | `env_name`, `has_default`, `has_env_var` (`env_default` is masked on read — see below) |
| `keyring` | the file holds `{{SECRET:name}}` | `secret_name` |
| `empty` | no value configured | — |

**A read never returns a literal secret.** `GET /api/v1/config` serialises a
masked copy of the document: a stored literal comes back as
`{"mode": "literal", "value": "", "has_value": true}`, `env` and `keyring`
fields stay reference-only (`env_name` / `secret_name`, no resolved value).
Provider header values (`providers.<name>.headers`) are credentials too — the
transport takes them verbatim, so `Authorization`, `X-Api-Key` or a gateway
token can live there — so every header value is masked the same way: the read
returns the header **names** with empty values, and an empty value on write
means *keep the stored one*.
`has_value` is what lets a client tell a saved secret (`has_value: true`, empty
`value`) apart from a field with nothing configured (`mode: "empty"`).
`meta.secrets_by_path` maps each secret path to the mode found on disk
(`literal` / `env` / `keyring` / `empty`).

**An `{{ENV_NAME:default}}` fallback is a literal secret too.** The text after
the colon is the credential the runtime uses when the variable is unset, so the
read masks it as well: an `env` field that stores a fallback comes back as
`{"mode": "env", "env_name": "NAME", "has_default": true, "has_env_var": false}`
with no `env_default`, and one without a fallback carries `has_default: false`.
`has_default` is to the fallback what `has_value` is to a stored literal — the
only way a client can tell the two apart.

**Reading twice is safe; writing a read-back document is a no-op.** The masked
shape is exactly the shape the write side treats as *keep* (next section), so a
client that fetches the document, changes one unrelated field and saves it back
preserves every credential byte-for-byte in `config.json`.

Rationale: the config document used to carry literal secrets in cleartext, so
any masking client — or anything that could read the document, e.g. a browser
holding the bearer token — could exfiltrate them, and a client that dropped an
unknown field could destroy them. See `#465`.

#### Save Editable Config Document

```http
PUT /api/v1/config
Content-Type: application/json

{
  "config": { ... }
}
```

The body is the whole editable document (the same shape `GET` returns) and is
applied as a delta over `config.json`: a field the document models takes the
document's value, and anything the document does not model (unknown keys,
sections, `{{ENV_…}}` placeholders the client echoed back) is preserved. A field
omitted from the body keeps its stored value.

The three map sections — `providers`, `commands` and `session.identity_links` —
are replaced by the map the body carries, so removing an entry from the map
removes it from the file (that is how the Web UI deletes a provider, a command
or an identity link); a section the body omits entirely is left untouched, so a
partial document cannot wipe a map it does not mention. An empty map (`{}`)
therefore clears the section, and so does an explicit `null`: `"providers": null`,
`"commands": null` and `"session": {"identity_links": null}` all clear their
section (merge-patch semantics — absent keeps, `{}` and `null` clear). `null`
is not symmetric for the session block itself: `"session": null` keeps the
stored `identity_links`, because the block is a struct and `null` changes
nothing in it.

**Secret write semantics** — for each secret field above:

| what the client sends | result |
| --- | --- |
| omitted | keep the stored value |
| `{"mode": "literal", "value": ""}` — or `has_value: true` with no value | **keep the stored literal** (contract change, see below) |
| `{"mode": "literal", "value": "new"}` | replace the stored value with `new` |
| `{"mode": "env", "env_name": "NAME"}` | store `{{ENV_NAME}}`, keeping a stored fallback (`{{ENV_NAME:default}}`) |
| `{"mode": "env", "env_name": "NAME", "env_default": "d"}` | store `{{ENV_NAME:d}}` (replaces a stored fallback) |
| `{"mode": "keyring", "secret_name": "name"}` | store `{{SECRET:name}}` |
| `{"mode": "empty"}` | **clear** the value (the key is removed from the file) |

`providers.<name>.headers` follows the same keep rule without the secret object:
the value a client sends is stored as-is, an empty value restores the stored
value of that header, a header the body omits from the map is deleted, and a
new header name is added.

The keep rule is deliberate: a masked read cannot hand the value back, so a
client has no way to re-send it, and an empty literal is indistinguishable from
"unchanged". The same holds for a masked env fallback: omitted (or sent back
without `env_default`) keeps `{{ENV_NAME:default}}` byte-for-byte, an explicit
`env_default` replaces it, and only `{"mode": "empty"}` drops the reference
together with its fallback. **`{"mode": "literal", "value": ""}` therefore means
keep, not clear** — clearing is `{"mode": "empty"}`, which is what the Web UI's
*Empty* button sends and what any other client must send to delete a credential.
Before `#465` an empty literal was only ever dropped on write, so a client that
meant "clear" was already broken; the explicit `empty` mode is the supported
way.

Validation (`ValidateEditableDocument` plus the runtime `ToConfig()` check) runs
on the **restored** document — the one carrying the real values — so a masked
document cannot fail validation over the secrets it is not allowed to see. The
response body carries the masked document and the metadata, exactly like `GET`;
it never contains a literal secret either.

#### Validate Editable Config Document

```http
POST /api/v1/config/validate
Content-Type: application/json

{
  "config": { ... }
}
```

Validation responses include structured errors with `path`, `message`, and `code`.
The submitted document is restored against the stored config with the same rules
as a save (empty literal = keep), so validating the document returned by `GET`
reports the verdict a `PUT` of it would, and the endpoint never reports a missing
credential the client cannot see.

### Tools, Models, Skills, Status, Channels

```http
GET /api/v1/tools
GET /api/v1/models?agent_id=<agent_id>&session_key=<session_key>
GET /api/v1/skills
GET /api/v1/status
GET /api/v1/channels
```

Notes:

- `/api/v1/tools` currently returns a compact static tool list for client UX
- `/api/v1/status` reports runtime status, uptime, agents, channels, and version

#### Skills

`GET /api/v1/skills` lists the skills the default workspace sees: its own
`<workspace>/skills` directory plus the shared `<leleDir>/skills` directory and
lele's built-ins, deduplicated by name (workspace wins over global, global over
built-in). Each entry carries `source` (`workspace` | `global` | `builtin`) and
`enabled`.

Install and remove are destination-aware through an optional `scope`.

```http
POST /api/v1/skills
Content-Type: application/json

{ "url": "owner/repo", "scope": "global" }
```

- `scope` is optional and defaults to `"workspace"`.
  - `"workspace"` writes to `<default workspace>/skills/<name>`.
  - `"global"` writes to `<leleDir>/skills/<name>`, the directory shared by
    every agent, and invalidates the cached system prompt of every agent.
- 201 returns `{"skill_id": "<name>", "message": "Skill '<name>' installed (<scope>)"}`.
- Any other `scope` value is rejected with 400 `invalid_scope`, whose message
  names both valid values; nothing is written.

```http
POST /api/v1/skills/install-batch
Content-Type: application/json

{ "repo": "owner/repo", "skills": ["weather"], "scope": "global" }
```

The batch route takes the same `scope` values with the same default and the
same 400. 200 returns `{"scope": "<resolved scope>", "installed": [...],
"count": <n>, "message": ...}`; skills already installed are skipped.

```http
DELETE /api/v1/skills/{name}
```

Removal resolves the name against the loader's view and dispatches to the
directory that actually holds it: 200 for a `workspace` or `global` skill, 403
`builtin_skill` for one shipped with lele (shared, not removable), 404
`not_found` when no installed skill has that name.

### MCP Servers

Management view of the layered `mcp.json` stack (rules in `docs/mcp.md`): two
read endpoints (merged inventory, layer file contents), three write endpoints
(toggle one server, save one layer file, validate a draft — the last is a dry
run), plus five OAuth login endpoints (start, poll, complete, cancel and log
out — see [OAuth Login Routes](#start-an-oauth-login)). All of them take
`agent_id` and resolve that agent's own layer files; the file routes never
expand `${VAR}`, and none touches a file outside the allowed roots below.

#### Get Merged Inventory

```http
GET /api/v1/mcp?agent_id=main
```

Response (200 OK): the layer list (low → high, aliased roots folded) plus
one row per server NAME — the winning copy only, with inert copies below it
listed under `shadowed`:

```json
{
  "agent_id": "main",
  "layers": [
    { "layer": "global", "path": "/home/user/.lele/mcp.json", "exists": true },
    { "layer": "agent", "path": "/home/user/.lele/workspace/mcp.json", "exists": false }
  ],
  "servers": [
    {
      "name": "filesystem",
      "layer": "global",
      "path": "/home/user/.lele/mcp.json",
      "effective": "enabled",
      "defines": true,
      "server": {
        "kind": "stdio",
        "command": "npx",
        "description": "Read and write files under ~/notes",
        "args": 3,
        "env_keys": ["LOG_LEVEL"]
      }
    }
  ]
}
```

`effective` is `enabled`, `disabled` or `invalid`; `shadowed[].reason`
names the winning layer (`"shadowed by <layer>"`). `server` carries raw,
unexpanded strings and env/header key **names** (`env_keys`/`header_keys`)
only — values never cross the wire.

Each row may also carry a secret-free `auth` member, omitted when the row has
no auth story to tell (no `url`, no header carrier and no stored state):
`"auth": { "required": true, "authenticated": false, "method": "oauth" }`.
`required` is true when the entry declares `auth.type: "oauth"` or a `401` was
recorded for that name+URL; `method` is `"oauth"`, `"headers"` or `""`; and
`authenticated` is true only when a usable credential already exists in the
agent's MCP auth store (`<lele dir>/mcp-auth.json`, whose token and client
secret live in the lele keyring when that module is enabled) — i.e. when no
login is needed. Booleans and one
fixed word: no token, `client_id` or header value is ever reported, and having
header keys alone does **not** make a server `required`.

```bash
curl -H "Authorization: Bearer <token>" \
  "http://127.0.0.1:18793/api/v1/mcp?agent_id=main"
```

Errors:

- `400 agent_id_missing` — `agent_id` was not supplied
- `404 agent_not_found` — the agent is not in the live registry
- `500 mcp_unavailable` — the loop cannot expose this agent's `mcp.json` roots

#### Get Layer File Contents

```http
GET /api/v1/mcp/{layer}/raw?agent_id=main
```

`layer` ∈ `global` | `agent` | `project`. `auto` is refused here (the
endpoint answers "which physical file backs this layer", so callers pick one
explicitly and see aliasing via `aliased_with`).

Response (200 OK): the literal file bytes in `content`, `${VAR}` never
expanded. A missing file is not an error (`exists: false`, `content: ""`).

```json
{
  "layer": "agent",
  "path": "/home/user/.lele/workspace/mcp.json",
  "exists": true,
  "content": "{\n  \"mcpServers\": {\n    \"filesystem\": { ... }\n  }\n}\n",
  "aliased_with": ["project"]
}
```

```bash
curl -H "Authorization: Bearer <token>" \
  "http://127.0.0.1:18793/api/v1/mcp/agent/raw?agent_id=main"
```

Errors:

- `400 invalid_layer` — `layer` is not `global`, `agent` or `project` (checked before any path resolution)
- `400 agent_id_missing` — `agent_id` was not supplied
- `400 mcp_layer_unavailable` — the layer has no root for this agent (empty root); nothing is read or created
- `403 mcp_path_not_allowed` — the layer file resolves outside the allowed trees
  (the user's home directory, `/tmp`, `/var/folders`, or the process's current
  working directory). The SAME guard runs on the raw PUT (before the body is
  decoded) and on the toggle (before the write), so all three routes answer this
  403 with this code; the inventory GET and the dry run need no guard because
  neither opens a file.
- `404 agent_not_found` — the agent is not in the live registry
- `413 mcp_file_too_large` — the layer file exceeds 1 MiB
- `500 mcp_read_failed` — stat or read of the layer file failed
- `500 mcp_unavailable` — the loop cannot expose this agent's `mcp.json` roots

*Server-side routing note:* from a client's point of view this route is still
`GET /api/v1/mcp/{layer}/raw`, with the same handler, file and status codes — but
it is *registered* as `GET /api/v1/mcp/{layer}/{doc}` behind a shim that serves
only `doc == "raw"` (any other `{doc}` is a plain `404`), because `ServeMux`
cannot register that literal path next to the OAuth poll route
`GET /api/v1/mcp/auth/{flow_id}`. The one collapse the widened pattern causes:
`GET /api/v1/mcp/auth/raw` is now answered by that poll route (`400
invalid_request`, a malformed flow id) instead of by this read (`400
invalid_layer`) — the literal `auth` segment must win for the poll route to
exist at all.

#### Enable or Disable One Server

```http
PUT /api/v1/mcp/{layer}/servers/{name}/toggle?agent_id=main[&force=true]
```

Body: `{"enabled": bool}` (strict — any other body is a `400`). The API speaks
`enabled`; `mcp.json` stores `disabled`, so the two are spellings of one state.
`layer` ∈ `global|agent|project|auto`; `auto` resolves to the layer that owns
the winning copy.

Response (200 OK): the post-write view. `effective`/`effective_layer` are
re-read AFTER the write, so they show the new state; `changed` is false for a
no-op re-application (the write still happened):

```json
{
  "name": "filesystem",
  "enabled": false,
  "changed": true,
  "removed": true,
  "created": false,
  "layer": "global",
  "path": "/home/user/.lele/mcp.json",
  "effective": "disabled",
  "effective_layer": "global"
}
```

Re-enabling a server whose addressed-layer entry is a pure
`{"disabled": true}` stub DELETES that entry instead of writing
`"disabled": false` (`removed: true`) — a leftover stub would keep shadowing
the lower layer that actually defines the server.

Errors, in the order the handler checks them:

- `400 invalid_layer` — `layer` is not `global`, `agent`, `project` or `auto`
- `400 agent_id_missing` / `404 agent_not_found` / `500 mcp_unavailable` — as above
- `400 invalid_request` — `name` is empty or not a legal server name
- `400 body_invalid` — the body is not `{"enabled":bool}`
- `404 mcp_server_not_found` — `name` is not declared in that layer (`auto`: in none of them)
- `400 mcp_entry_invalid` — the name's EFFECTIVE verdict is `invalid`: an entry
  that is not an object with a usable transport cannot carry a `disabled` flag,
  and toggling it would mask the invalid verdict behind a legit-looking
  enabled/disabled state. The rule holds in BOTH directions; the message points
  at the raw editor, the only way to repair the entry.
- `400 mcp_layer_required` — `auto` could not resolve an owning layer
- `409 mcp_entry_shadowed` — writing `name` into a layer that does not hold the
  winner would overwrite a losing copy; retry with `?force=true`. `details`
  carries `owner_layer` and `owner_path`.
- `400 mcp_stub_layer_not_allowed` — a DISABLE that would create a stub in a
  layer ranked BELOW the winning layer is inert (the winner keeps serving), so
  it is refused; the message names the winning layer.
- `400 mcp_layer_unavailable` — the resolved layer has no root for this agent
- `403 mcp_path_not_allowed` — shared path guard (see GET raw)
- `500 mcp_write_failed` — the write failed. It is also the answer when the
  layer file's top-level value is not an object (array/string/number): there is
  no safe place for the flag, the writer refuses to touch the bytes, and the raw
  editor is the way out (`null` is the one exception — the writer treats it as an
  empty document and creates the stub). The same content sent to `PUT …/raw`
  answers `422 config_invalid` instead, because that route validates before
  writing.

#### Save a Layer File

```http
PUT /api/v1/mcp/{layer}/raw?agent_id=main
```

Body: `{"content": string}` — the complete replacement for ONE layer file,
written byte for byte (what the editor shows is what lands on disk, an atomic
temp+rename). `layer` ∈ `global|agent|project` (`auto` refused: a save must name
its physical target). A file that does not exist yet is created (parents
included) when `content` is a valid MCP document; invalid content is never
written.

Response (200 OK): the same shape as GET raw, echoing the bytes just written
(no read-back) plus the per-entry `warnings` the content carries:

```json
{ "layer": "agent", "path": "/home/user/.lele/workspace/mcp.json", "exists": true, "content": "{ … }", "aliased_with": ["project"], "warnings": ["mcpServers.git: unknown field \"timeout\""] }
```

Errors, in the order the handler checks them:

- `400 invalid_layer` — `layer` is not `global`, `agent` or `project`
- `400 agent_id_missing` / `404 agent_not_found` / `500 mcp_unavailable` — as above
- `400 mcp_layer_unavailable` — the layer has no root for this agent
- `403 mcp_path_not_allowed` — shared path guard, checked BEFORE the body is decoded
- `400 body_invalid` — the body is not `{"content":string}` (the route also caps
  the request at 1 MiB, so an oversized body fails here, never reaching the write)
- `413 mcp_file_too_large` — `content` exceeds 1 MiB (defence in depth; the route
  limit makes it unreachable today)
- `422 config_invalid` — the content is not a valid MCP document (not JSON, no
  `mcpServers` object, wrong root type). Nothing is written. Per-entry problems
  are NOT fatal here: they ride along as `warnings` on a 200, because fixing a
  broken entry is exactly what this editor is for.
- `500 mcp_write_failed` — the write failed (parent or file)

#### Validate Content (Dry Run)

```http
POST /api/v1/mcp/validate?agent_id=main
```

Body: `{"layer": string, "content": string}`. `layer` accepts
`global|agent|project|auto`; it is validated as a string only — the dry run
never addresses or touches a file. The endpoint NEVER writes, creates a file,
or reloads.

Response: always **200** once the request itself is well formed, even for
invalid content — the client renders the verdict instead of parsing HTTP codes:

```json
{ "valid": false, "warnings": ["mcpServers.filesystem: unknown field \"timeout\""], "error": "mcpServers.git: missing transport (command or url)" }
```

`valid` reflects FATAL envelope problems only (root not an object, no
`mcpServers` object, an entry not an object, no usable transport, `disabled`
not a boolean, duplicate names once aliased roots fold together). Everything
else — unknown fields, bad enums, empty names, non-string env/header values —
is a warning. Errors: `400 agent_id_missing` / `404 agent_not_found` /
`500 mcp_unavailable` / `400 body_invalid` / `400 invalid_layer`.

#### Start an OAuth Login

```http
POST /api/v1/mcp/servers/{name}/auth?agent_id=main
```

No request body (a body, if sent, is ignored — the route is body-limited for
symmetry with the other write routes). `{name}` is resolved from the **winning**
copy of the layered stack (the same merge the inventory reports), so the login
authorizes exactly the entry that would be dialed.

Response (200 OK): the flow handle, plus the URL the **client** must show. The
gateway never opens a browser (`OpenURL` stays nil for REST): it may be headless
or on another machine, so showing `auth_url` is the caller's job.

```json
{
  "flow_id": "9f2c1b7a4e5d4c3b8a1907f6e5d4c3b2",
  "auth_url": "https://as.example.com/authorize?client_id=lele&state=…&code_challenge=…",
  "redirect_uri": "http://127.0.0.1:49152/callback",
  "expires_at": "2026-02-11T15:09:12.345678901Z"
}
```

`auth_url` is the authorization URL (it carries the *public* client id, the CSRF
`state` and the PKCE challenge — never a secret). `redirect_uri` is the loopback
redirect the flow really bound (the ephemeral port resolved), which is the URI
the browser must come back to; on a gateway that cannot receive that callback,
use the [manual paste](#complete-an-oauth-login-manual-paste) route instead.
`expires_at` is the **route's** own deadline (`start + 5m`, matching the login
engine's budget): after it the `flow_id` stops resolving and the loopback
listener is released.

Starting a second flow for the same `agent_id` + `{name}` **replaces** the
first: the old flow is cancelled (its listener freed, so the new flow can bind
the same pinned port) and its id stops resolving. When it succeeds the response
is always a working `auth_url`, so a retry is safe; if the replacement then
fails, the answer is the error below and the pair is left with **no** live flow
(the released one cannot be re-started with the same `auth_url`).

```bash
curl -X POST -H "Authorization: Bearer <token>" \
  "http://127.0.0.1:18793/api/v1/mcp/servers/issues/auth?agent_id=main"
```

Errors, in the order the handler checks them:

- `400 invalid_request` — `name` is empty
- `400 agent_id_missing` / `404 agent_not_found` / `500 mcp_unavailable` — as above
- `404 mcp_server_not_found` — `{name}` is declared in no layer, or is known but
  has no resolved configuration (disabled or invalid; the message names the
  verdict and points at the raw editor)
- `501 mcp_auth_not_supported` — the entry is local (stdio, no `url`), or the
  remote server advertises no dynamic client registration endpoint and the entry
  configures no `client_id`
- `503 mcp_auth_disabled` — there is no usable auth store for this agent to
  persist a login in (no lele directory to store the auth record under)
- `409 mcp_auth_not_required` — the server completed the plain handshake without
  asking for credentials, so there is nothing to authorize
- `502 mcp_auth_failed` — any other flow failure (probe, discovery, registration,
  authorization URL)

#### Poll an OAuth Login

```http
GET /api/v1/mcp/auth/{flow_id}?agent_id=main
```

Response (200 OK) — the same shape is returned by a successful
[complete](#complete-an-oauth-login-manual-paste):

```json
{
  "flow_id": "9f2c1b7a4e5d4c3b8a1907f6e5d4c3b2",
  "server": "issues",
  "state": "pending",
  "authenticated": false
}
```

`state` ∈ `pending` | `done` | `error`. `error` is omitted unless there is one
(`omitempty`), and it is a value-free rendered message: it may name an OAuth
error code (`invalid_grant`) or one of the engine's fixed sentinels, never a
token, an authorization code, a PKCE verifier or a secret. A cancelled flow
reports the literal `"canceled"`. `authenticated` is rebuilt at poll time from
the same resolved config the flow was started with, and is true only once a
usable stored credential exists — so it answers "can this gateway use the server
now?", not "is there a record on disk?".

`error` is deliberately **ambiguous** and must not be read as terminal:

- A **retryable** attempt failure (a failed token exchange, or a `state` that
  does not match the flow's CSRF state) reports `state: "error"` while leaving
  the flow **open**: the browser can be re-driven, or a corrected redirect
  URL/code pasted with [complete](#complete-an-oauth-login-manual-paste), and a
  later success moves the flow to `done`. A client must keep its paste box
  available whenever `state == "error"`. The REST shape carries no extra flag
  for this — the terminal cases are the ones that name their cause.
- **Terminal** outcomes are cancel and timeout (and a one-shot loopback callback
  exchange that can no longer be retried); a cancelled flow reports `"canceled"`,
  a timeout reports its own message, and once the registry reaps the flow (at
  `expires_at`) the id no longer resolves at all.

Observing the `pending` → `done` transition is what makes the gateway **reload
its MCP connections**, exactly once per flow: the credential only becomes
visible to the connection manager when it re-fingerprints the config, so without
that reload the cached connection would stay unauthenticated for the life of the
process. The claim is shared by the poll and by a successful
[complete](#complete-an-oauth-login-manual-paste) (they write the same status),
so concurrent polls of the same completed flow reload once, not N times, and no
other outcome reloads through either route — a start, a failed exchange and a
cancel all leave the manager alone (the
[logout](#forget-a-stored-credential-logout) route fires its own single reload
after a successful forget).

Errors: `400 agent_id_missing` / `404 agent_not_found` / `500 mcp_unavailable`;
`400 invalid_request` — `{flow_id}` is not 32 lowercase hex characters;
`404 mcp_auth_flow_not_found` — unknown, expired/reaped, cancelled-and-reaped, or
created by **another** `agent_id` (the three are indistinguishable by design).

#### Complete an OAuth Login (Manual Paste)

```http
POST /api/v1/mcp/auth/{flow_id}/complete?agent_id=main
Content-Type: application/json

{ "code": "<code from the redirect URL>", "state": "<state from the redirect URL>" }
```

The manual half of the flow: the client shows `auth_url`, the user logs in, the
authorization server redirects to a URI this gateway does not serve (a gateway
on another machine cannot receive the loopback callback), and the code is pasted
back here. `state` is optional but should be sent: the engine refuses a
non-empty `state` that does not match the flow's own CSRF state **before**
attempting the exchange, and that refusal leaves the flow open and retryable.

Response (200 OK): the same status shape a poll returns, already terminal, so
the client needs no second request:

```json
{
  "flow_id": "9f2c1b7a4e5d4c3b8a1907f6e5d4c3b2",
  "server": "issues",
  "state": "done",
  "authenticated": true
}
```

Errors: those of the [poll](#poll-an-oauth-login), plus `400 body_invalid` (the
body is not `{"code":…,"state":…}`) and `400 invalid_request` (blank `code`),
plus `502 mcp_auth_failed` for a failed exchange — which leaves the flow
**open**: retry this same route on the **same** `flow_id` with a fresh code. The
exchange runs under the request's context, so a client that abandons the request
abandons that attempt (which is safe precisely because the flow stays retryable).

#### Cancel an OAuth Login

```http
DELETE /api/v1/mcp/auth/{flow_id}?agent_id=main
```

Response: `204` with an empty body. Cancelling stops the flow and releases its
loopback listener **immediately** — a client that abandons a login should call
this rather than wait for the TTL — and the flow then reports `state: "error"`
with `error: "canceled"` if it is polled again. It is best-effort **idempotent**:
`204` for a flow that is already terminal but still in the registry, and `404
mcp_auth_flow_not_found` only once the id no longer resolves (unknown, expired,
reaped, or another agent's). Cancelling never reloads.

Errors: as the [poll](#poll-an-oauth-login) — including the `400
invalid_request` for a malformed `{flow_id}` and the `404` for one that does not
resolve.

#### Forget a Stored Credential (Logout)

```http
DELETE /api/v1/mcp/servers/{name}/auth?agent_id=main
```

Response: `204` with an empty body. Forgets **everything** stored about
`{name}` — the token *and* the dynamic client registration — through the same
primitive `lele mcp logout` and the TUI/WebUI **Sign out** action use. Any live
flow for that `agent_id` + `{name}` is cancelled first, so a login that completes
after the logout cannot re-store the credential that was just removed, and the
gateway reloads its connections exactly once on success.

Idempotent: a known server with nothing stored is a successful `204` no-op,
while a `{name}` that is in no layer **and** has no stored record is `404
mcp_server_not_found` — a typo must be visible. A stored record that outlives its
`mcp.json` entry (the user edited the file after logging in) is exactly what this
route exists to clear.

Errors: `400 invalid_request` (empty `name`); the shared `400 agent_id_missing` /
`404 agent_not_found` / `500 mcp_unavailable`; `404 mcp_server_not_found` (see
above); `503 mcp_auth_disabled` when this agent has no usable auth store at all,
and `502 mcp_auth_failed` when the store refuses to clear the record.

#### OAuth Login Routes: One Handle, No Secrets

- **Nothing value-shaped crosses these routes.** No field on any of the five
  ever carries a token, an authorization code, a PKCE verifier, a `client_id` or
  a `client_secret`. The responses carry a flow id, the authorization URL the
  user's browser must visit (where a *public* client id legitimately appears),
  the redirect URI, a deadline, three state words, a rendered error message and
  one boolean. The stored credential lives only in the agent's MCP auth store on
  the gateway: the token and client secret in the lele keyring
  (`mcp.<server>.auth`) when that module is enabled, and in
  `<lele dir>/mcp-auth.json` (mode `0600`) when it is not.
- **The flow id is the only handle.** It is 128-bit `crypto/rand` hex — 32
  lowercase hex characters — never a counter and never derived from the server
  name.
- **It is bound to the `agent_id` that created it.** A flow id presented with a
  different `agent_id` is `404 mcp_auth_flow_not_found`, the same answer as an
  unknown or expired one, so the route leaks nothing about other agents' flows.
- A **malformed** flow id (wrong length, uppercase, non-hex) is `400
  invalid_request`, not a missing resource: the shape is validated before any
  lookup. Only a well-shaped id that nobody holds is `404`.
- Flows are **not storage**: an id that is never polled and never cancelled stops
  resolving at `expires_at` (`start + 5m`) and its loopback listener is released
  by the next lookup that sweeps it. There is no reaper goroutine and no
  background process to wait for.
- All five routes are bearer-guarded (`withAuth`) and take `agent_id` as a
  **required** query param, exactly like the five routes above.

#### OAuth Route Error Codes

| Code | Status | When |
| --- | --- | --- |
| `invalid_request` | 400 | malformed `{flow_id}` (not 32 lowercase hex), blank `code` in the complete body, or an empty `{name}` |
| `mcp_auth_flow_not_found` | 404 | unknown, expired/reaped, cancelled-and-reaped flow id, or one created by another `agent_id` |
| `mcp_auth_not_required` | 409 | the server needs no credentials (it served the plain handshake) — start only |
| `mcp_auth_not_supported` | 501 | the entry is local (stdio, no `url`), or the remote server advertises no registration endpoint and no `client_id` is set — start only |
| `mcp_auth_disabled` | 503 | no usable auth store for this agent — start (nothing to persist a login in) and logout (nothing to clear) |
| `mcp_auth_failed` | 502 | any other flow failure: probe, discovery, registration, token exchange, or logout store failure |
| `mcp_server_not_found` | 404 | start: `{name}` has no resolved configuration; logout: `{name}` is in no layer **and** has no stored record |
| `body_invalid` | 400 | the complete body is not `{"code":…,"state":…}` |
| `agent_id_missing` (400) / `agent_not_found` (404) / `mcp_unavailable` (500) | — | the shared `agent_id` → paths resolution, identical on all five routes |

## WebSocket API

Authenticate the handshake with one of three mechanisms, in order of
preference:

1. **Bearer subprotocol** (the only one a browser page can use). The client
   offers the `bearer` subprotocol followed by the token, and the server echoes
   `bearer` so the handshake completes:

   ```text
   ws://127.0.0.1:18793/api/v1/ws
   Sec-WebSocket-Protocol: bearer, <token>
   ```

2. **Authorization header** (non-browser clients):

   ```text
   ws://127.0.0.1:18793/api/v1/ws
   Authorization: Bearer <token>
   ```

3. **Query parameter** (deprecated, still accepted for old clients):

   ```text
   ws://127.0.0.1:18793/api/v1/ws?token=<token>
   ```

   The first query-string handshake within an hour logs a single WARN naming
   the deprecation — never the token. Query strings are copied into access logs,
   proxy logs and shell histories, which is why this form is on its way out.

Every credential the handshake carries is tried in that order, and the first one
that **validates** authenticates it: a stale `Authorization` header or an expired
subprotocol token falls through to the legacy `?token=` instead of rejecting a
handshake that used to succeed. The documented header form is
`Authorization: Bearer <token>`; the bare `Authorization: <token>` that predates
the prefix is still accepted. The deprecation warning is emitted only when the
query token is the credential that actually authenticated the handshake.

Optional query parameter:

```text
session_key=native:<client_id>[:suffix]
```

### Protocol

Messages follow a versioned envelope:

```json
{
  "v": 1,
  "id": "cmd-1-1712339123000",
  "event": "message",
  "data": { ... }
}
```

- `v` (number, optional) — protocol version (currently `1`, defined as `WSProtocolVersion` in the server). New clients should send `v: 1`. The field is optional for backward compatibility — if omitted, the server treats the message as v0.
- `id` (string, optional) — correlation ID for request-response pairing. When a client includes an `id` on an outbound event, the server echoes the same `id` in the corresponding ack response (`*.ack` events), enabling the client to correlate responses to requests.
- `event` (string) — event type.
- `data` (object) — event payload.

The server sends `v: 1` on all outbound events (`welcome`, `ack`s, `error`, streaming events, etc.). Clients should send `v: 1` on outbound events for forward compatibility. Clients that omit `v` will have their messages processed with v0 semantics (backward compatible fallback).

### Client Events

#### `message`

```json
{
  "event": "message",
  "data": {
    "content": "Hello",
    "attachments": ["/home/user/.lele/tmp/uploads/file.pdf"],
    "session_key": "native:client-id:1712339123",
    "agent_id": "main"
  }
}
```

#### `approve`

```json
{
  "event": "approve",
  "data": {
    "request_id": "approval-uuid",
    "approved": true
  }
}
```

#### `subscribe`

```json
{
  "event": "subscribe",
  "data": {
    "session_key": "native:client-id:1712339123"
  }
}
```

#### `unsubscribe`

```json
{
  "event": "unsubscribe",
  "data": {
    "session_key": "native:client-id:1712339123"
  }
}
```

#### `cancel`

Interrupts work on the client's own session. The optional `scope` picks how much is interrupted:

- `"session"` (default when `scope` is omitted) is a hard stop: the in-flight turn plus every subagent task, group run and background process owned by the session.
- `"turn"` interrupts only the in-flight turn; detached work (subagents, group runs, background processes) keeps running.

Any other `scope` value is rejected with an `error` event whose `code` is `payload_error` and no work is interrupted. The resulting `cancel.ack` echoes the effective `scope`.

```json
{
  "event": "cancel",
  "data": {
    "scope": "turn"
  }
}
```

A `cancel` without `data` behaves as `{"scope": "session"}`.

#### `ping`

```json
{
  "event": "ping",
  "data": {}
}
```

#### `typing`

Indicates the user is typing in a session. Currently a no-op on the server side (reserved for future use).

```json
{
  "event": "typing",
  "data": {
    "session_key": "native:client-id:1712339123"
  }
}
```

### Server Events

#### `welcome`

Sent immediately after connect. The envelope `v` field is set to `1` (the current `WSProtocolVersion`).

Includes:

- `client_id`
- `device_name`
- `session_key`
- `status`
- `agents`
- `server_time`
- `processing`

#### `message.ack`

Acknowledges accepted inbound messages. Includes `id` (correlation ID from the request) when provided.

#### `message.stream`

Streaming chunk payload:

```json
{
  "message_id": "uuid",
  "session_key": "native:client-id",
  "chunk": "partial response",
  "done": false
}
```

#### `message.thinking`

Emitted for streaming thinking/chain-of-thought content (when the model supports reasoning). Same shape as `message.stream` but conveys internal reasoning rather than the final response.

```json
{
  "message_id": "uuid",
  "session_key": "native:client-id",
  "chunk": "internal reasoning step..."
}
```

#### `message.complete`

Final assembled message payload (always emitted after streaming completes), including attachments when present.

```json
{
  "message_id": "uuid",
  "session_key": "native:client-id",
  "content": "Complete response text",
  "attachments": [
    {
      "name": "file.pdf",
      "mime_type": "application/pdf",
      "size": 1024,
      "path": "/home/user/.lele/tmp/uploads/uuid_file.pdf"
    }
  ]
}
```

#### `llm.retry`

Emitted while a failed model request is being retried, so the client can show the error and the attempt number instead of an idle spinner. Cleared by the next `message.stream`, `message.thinking`, `message.complete`, `tool.executing` or by the final error message.

```json
{
  "session_key": "native:client-id:timestamp",
  "attempt": 2,
  "max_attempts": 10,
  "wait_ms": 8000,
  "error": "429 Too Many Requests",
  "provider": "nanogpt",
  "model": "moonshotai/kimi-k2"
}
```

#### `tool.executing`

Emitted when a tool starts. Includes tool name, action, arguments, and optional `subagent_session_key` / `tool_call_id`.

```json
{
  "session_key": "native:client-id:timestamp",
  "tool": "web_search",
  "action": "Searching the web for...",
  "arguments": {
    "query": "latest news"
  },
  "tool_call_id": "call_abc123",
  "subagent_session_key": "subagent:subagent-9876543210"
}
```

#### `tool.result`

Emitted when a tool returns.

```json
{
  "session_key": "native:client-id:timestamp",
  "tool": "web_search",
  "result": "Search results...",
  "tool_call_id": "call_abc123",
  "subagent_session_key": "subagent:subagent-9876543210"
}
```

#### `subagent.result`

Emitted for async subagent outcomes when surfaced through the native channel.

```json
{
  "session_key": "native:client-id:timestamp",
  "tool": "subagent",
  "result": "...",
  "tool_call_id": "...",
  "subagent_session_key": "subagent:subagent-9876543210"
}
```

#### `approval.request`

Sent when user approval is required for a guarded action.

```json
{
  "id": "approval-uuid",
  "command": "rm -rf /tmp/test",
  "reason": "This action requires your approval"
}
```

#### `attachments`

Sent when attachment metadata is delivered separately from text.

#### `history.updated`

Emitted after a message is fully processed and persisted to storage. Signals that the client can safely refetch session history.

```json
{
  "session_key": "native:client-id:timestamp",
  "name": "Session Name"
}
```

It is also emitted mid-turn when the agent injects a subagent completion into a turn that is already running (the notice is persisted as a `[System: subagent] …` user message without a new turn starting). Those events carry `"reason": "subagent_notice"`; the payload shape is otherwise identical, so the same refetch handler applies.

The matching `subagent.result` event carries `metadata["resumed"]` (`"true"` when the parent owns the result) and, when the parent was already mid-turn, `metadata["injected"] == "true"`. `injected` means the running turn's notice queue ACCEPTED the result, not that mid-turn delivery is guaranteed: delivery is mid-turn unless that turn exits before draining its queue (LLM error, cancellation, iteration-limit exhaustion, tool failure), in which case the result is re-published as an ordinary inbound and delivered by the usual continuation turn. Do not treat `injected == "true"` as "no further turn will follow for this session".

#### `subscribe.ack`, `unsubscribe.ack`, `approve.ack`, `cancel.ack`, `pong`

Acknowledgement and control events for client-side state handling.

Each ack event echoes the `id` field from the client's original request for correlation.

Example response to a `subscribe` event with `id: "sub-1-1712339123000"`:

```json
{
  "v": 1,
  "id": "sub-1-1712339123000",
  "event": "subscribe.ack",
  "data": {
    "session_key": "native:client-id:timestamp",
    "processing": false
  }
}
```

#### `error`

Structured server-side error payload:

```json
{
  "code": "error_code",
  "message": "Error description"
}
```

## Session Key Rules

Accepted session key forms include:

- `native:<client_id>`
- `native:<client_id>:<timestamp-or-suffix>`
- `subagent:<task_id>` for subagent-related flows

Any paired client may read and drive any session key of the runtime: the runtime is single-user,
so sessions are routing labels, not per-client namespaces. Session creation is the exception — a new
key must be a bare UUID or `native:<caller_client_id>:<suffix>`, so a client cannot pre-claim a key
another client already uses.

## Security Notes

- tokens are validated server-side and tied to paired clients
- CORS is restricted to configured origins
- uploads are size-limited and cleaned up periodically
- WebSocket access requires a valid token (via Authorization header or query param)
- REST and WebSocket paths reject unknown callers, then serve every session to any paired client
  (the runtime is single-user: sessions are not security domains)
- request bodies are limited to 1MB
- WebSocket messages use protocol versioning for forward compatibility

## Related Docs

- `docs/agents-models-providers.md`
- `docs/cli-reference.md` — `lele agent list|stop|feedback|ask` client side
- `docs/tools_configuration.md`
- `docs/SKILL_SUBAGENTS.md`
