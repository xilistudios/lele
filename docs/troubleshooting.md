# Troubleshooting

This page covers common issues when running Lele locally.

## `Error loading config`

Check that the config exists:

```bash
lele status
```

If needed, recreate it:

```bash
lele onboard
```

## Web UI Loads But Cannot Connect

Check the gateway service:

```bash
lele status
lele gateway
```

Typical causes:

- gateway is not running
- native channel is not enabled
- pairing token expired
- CORS origin not allowed

## Pairing PIN Does Not Work

The pair endpoint answers `invalid PIN` for every PIN that cannot be redeemed,
so the reason is only visible in the server log (`Pairing attempt rejected`).
Typical causes:

- PIN expired
- five rejected attempts burned the PIN
- native channel config changed after generating the PIN
- too many paired clients already exist

A `pairing unavailable` answer (HTTP 500) means the server could not read from
`crypto/rand`; it is not a PIN problem, so retry instead of regenerating the
PIN.

Generate a fresh PIN:

```bash
lele client pin --device "Desktop"
```

## Model Not Available In UI Or Session

Check:

- the provider exists in `providers`
- the provider has the expected `models` aliases
- the session/agent is using the expected provider or explicit `provider:model`

See:

- `docs/agents-models-providers.md`
- `docs/model-routing.md`

## Provider Auth Problems

Check current auth state:

```bash
lele auth status
```

Re-authenticate if needed:

```bash
lele auth login --provider openai
lele auth login --provider anthropic
lele auth login --provider claude
lele auth login --provider gemini
lele auth login --provider google-antigravity
```

### Claude OAuth login (`--provider claude`)

`lele auth login --provider claude` runs the interactive Claude.ai OAuth browser
flow; if the loopback callback cannot be used it falls back to a manual paste.
In a headless environment, run the paste-code flow directly:

```bash
lele auth login --provider claude --paste-code
```

It prints the authorize URL and then reads the authorization code (or the full
callback URL) from stdin. On success the credential is stored under the
canonical key `anthropic` and the config is updated with
`providers.anthropic.auth_method = "oauth"`.

If a session reports that there is no API key or no `anthropic` credential
after an OAuth login, check:

- `lele auth status` — it lists the stored provider (`anthropic`) and its method.
- `providers.anthropic.auth_method` in config — it must be `oauth` for a Claude
  OAuth login (`token` is the paste-token flow).

### Gemini / Code Assist OAuth login (`--provider gemini`)

`lele auth login --provider gemini` runs the Google Code Assist OAuth browser
flow — the flow of the official `@google/gemini-cli`; if the loopback callback
cannot be used it falls back to a manual paste. In a headless environment, run
the paste-code flow directly:

```bash
lele auth login --provider gemini --paste-code
```

It prints the authorize URL and then reads the authorization code (or the full
callback URL) from stdin; Google's hosted redirect for this flow is
`https://codeassist.google.com/authcode`. On success the credential is stored
under the canonical key `gemini` (`gemini-cli` is an accepted alias and
normalizes to it) and the config is updated with
`providers.gemini.auth_method = "oauth"`.

`--device-code` is not available for gemini: it is rejected with
`device code flow is not available for gemini`. `lele auth logout --provider
gemini` (or `--provider gemini-cli`) removes the credential and clears
`providers.gemini.auth_method`.

If a session reports that there is no API key or no `gemini` credential after
an OAuth login, check:

- `lele auth status` — it lists the stored provider (`gemini`) and its method.
- `providers.gemini.auth_method` in config — it must be `oauth` for the Code
  Assist flow. Otherwise (or when `providers.gemini.api_key` is set) lele keeps
  using the Gemini developer API-key path, so the two configurations coexist
  under the same provider key.

While `providers.gemini.auth_method = "oauth"`, the Code Assist transport talks
to the Code Assist endpoint (`cloudcode-pa.googleapis.com`), so
`providers.gemini.api_base` is ignored, and per-request generation settings such
as `max_tokens` and `temperature` are not forwarded. Set an `api_key` (or remove
`auth_method`) to go back to the developer API-key path, where both apply.

## `read_video is not available: the current model supports neither video nor vision`

`read_video` is hidden (and blocked at execution time) unless the session
model's config sets the `video` **or** the `vision` capability flag:

```json
"models": {
  "gemini-2.5-pro": {
    "model": "google/gemini-2.5-pro",
    "video": true
  }
}
```

Set the flag on the model entry under `providers.<name>.models`:

- `"video": true` — native `video_url` delivery (video-only models use this;
  with both flags, `mode=auto` picks native).
- `"vision": true` — models without native video get `read_video` through
  frames mode (keyframes + transcript); no `video` flag needed.

Providers that accept the `video_url` content part: OpenRouter (Gemini,
Qwen-VL, Kimi, Grok routes), xAI Grok, Qwen-VL (DashScope/vLLM/Ollama), and
Moonshot Kimi via plain URLs (Moonshot's own Files API `ms://` file ids are
not supported in lele v1). OpenAI and Anthropic do **not** accept native
video — leave `video` unset there and rely on `vision` (frames mode).

### `frames mode requires ffmpeg and ffprobe on PATH`

Frames mode (keyframes + transcript, used for vision-only models) shells
out to `ffmpeg`/`ffprobe` at call time — an optional runtime dependency,
not bundled with lele. Install ffmpeg (provides both binaries), e.g.
`sudo apt install ffmpeg` or `brew install ffmpeg`, so both resolve on
`PATH`. Alternative: enable native video via the model's `"video": true`
flag so `mode=auto` delivers a `video_url` instead and never touches
ffmpeg.

### Provider returns 400 on `video_url`

The endpoint rejected the `video_url` content part: that provider/model route
does not accept inline video. Disable `"video": true` for that model — with
`"vision": true` set, `mode=auto` then falls back to frames mode (or the tool
becomes hidden again if `vision` is also unset) — or route the model through a
provider that supports it (see the provider matrix in
`docs/agents-models-providers.md`).

## No Channels Enabled

If `lele gateway` starts but warns that no channels are enabled, check the `channels` section in config and verify the required credentials are present.

## File Upload Fails

Typical causes:

- file exceeds `max_upload_size_mb`
- invalid multipart request
- upload directory could not be created

## Native Session Access Denied

The native API rejects a caller the `AuthManager` does not know, so `403 session_forbidden`
means the client behind the token is no longer paired (revoked, or paired by another process
whose store has not been reloaded yet). Re-pair the device and retry.

Sessions themselves are not restricted: the runtime is single-user, and any paired client may
read and drive any session key.

## Web Server Not Starting

Check:

- another process already uses the port
- web assets were not built

Rebuild if needed:

```bash
make build
```

Inspect the gateway log (the gateway serves the web UI):

```text
~/.lele/logs/errors-YYYY-MM-DD.log
```

## Gateway Starts But Channel Does Not Respond

Typical causes:

- missing token or URL in channel config
- external webhook/bridge not reachable
- provider credentials missing

## TUI shows duplicated status or input rows

Symptom: in the TUI, the status line (`Processing…` / `Done in …`) or the input
placeholder (`Ask anything…`) appears two or three times, stacked, with the
real one at the bottom.

Both known causes are fixed in the client, so a recent build should not do it:

- **The frame layout moved.** When the bottom block (status line, queue band,
  autocomplete popup, input bar, bottom bar) shifts by one or more rows, the
  renderer's per-row cache has to be dropped or the old rows survive. The model
  now asks for one full repaint on every layout change (and only then).
- **A frame line wrapped in the terminal.** A line that the terminal measures
  one cell wider than the TUI does — East Asian "ambiguous" glyphs such as `●`,
  `→` or `·` rendered double width — used to wrap and push every row below it
  down by one. Autowrap is now disabled for the duration of the TUI session and
  restored on exit.

If it still happens, note the terminal (name and version), the terminal size
and whether the terminal is configured to draw ambiguous-width characters as
double width, and open an issue with that information.

## Logs To Inspect

- `~/.lele/logs/info-YYYY-MM-DD.log`
- `~/.lele/logs/errors-YYYY-MM-DD.log`

## Related Docs

- `docs/installation-and-onboarding.md`
- `docs/channel-setup.md`
- `docs/client-api.md`
