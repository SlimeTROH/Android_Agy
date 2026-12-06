# AndroidAgy backend

AndroidAgy pairs an Android client with a PC bridge. The bridge joins native records by conversation ID from the shared Antigravity store. The relay authenticates devices, tracks host presence, and routes commands and events. The same relay implementation runs as a standalone VPS service and inside the bridge.

## Topology

```mermaid
flowchart LR
    phone[Android client]
    edge[Caddy reverse proxy when used]
    relay[Standalone Go relay]
    bridge[PC Go bridge]
    lan[Embedded Go relay]
    acp[agy acp stdio]
    desktop[Desktop loopback Connect API]
    files[Desktop JSONL transcripts]

    phone <-->|HTTPS and WSS with Caddy| edge
    edge <--> relay
    phone <-->|HTTPS and WSS with native TLS| relay
    relay <-->|Outbound host WebSocket| bridge
    phone <-->|HTTP and WS in LAN mode| lan
    lan <-->|Local host WebSocket| bridge
    bridge <-->|JSON-RPC 2.0| acp
    bridge <-->|HTTP and JSON| desktop
    files --> bridge
```

- **VPS relay**. The PC opens an outbound `wss://relay.example.com/ws/host`. Android uses the same public origin for REST and `wss://relay.example.com/ws/client`. TLS protects credentials in transit. A separate Bridge–Android key encrypts content through the relay and any TLS proxy.
- **LAN direct**. The bridge starts an embedded relay on `0.0.0.0:8787` by default and advertises the PC's LAN IPv4 address. The PC connects to it through loopback. Android connects across the LAN using the QR origin. Content remains end-to-end encrypted over HTTP/WS. TLS is needed to protect pairing and routing credentials from observation in transit.
- The pairing page listens on `127.0.0.1:8788/pair` in both modes. It displays the QR and six-digit code, relay origin, expiry, and current host WebSocket status. The terminal prints the pairing code and a QR. **New pairing code** invalidates the previous unclaimed credential.
- Desktop's CSRF token, its on-disk transcripts, and the ACP stdio connection are accessed on the PC. The bridge publishes normalized events and sends native engine responses as needed. A paired device can control the host's agent in the selected host directory and can act on Desktop conversations reachable from that profile.

## Pairing and authentication

The bridge generates a stable host ID and a random host credential in `<bridge-state-dir>/host.json`. The host sends `Authorization: Bearer <host credential>` and `X-AGY-Host-ID`. A new host also presents `X-AGY-Enrollment-Key`. The relay verifies this key on first enrollment, then stores a hash of the individual host credential and the host name. Keep the enrollment key on the VPS and PC. The embedded relay generates its initial enrollment key locally.

| HTTP request | Authorization | Result |
| --- | --- | --- |
| `GET /api/v1/health` | Public | `200` with `{"status":"ok"}` |
| `GET /api/v1/relay/info` | Public | `status`, `mode`, `openEnrollment`, and `e2eeSupported` |
| `POST /api/v1/pair/create` | Host | `200` with `pairCode`, `pairToken`, `expiresAt`, and `qr` |
| `POST /api/v1/pair/claim` | Pairing code or token | `200` with `deviceToken`, `deviceId`, `hostId`, `wsUrl`, and `expiresAt` |
| `GET /api/v1/hosts` | Device JWT | `200` with `{"hosts":[HostInfo]}` for that token's host |
| `POST /api/v1/attachments` | Device JWT | `200` with a staged `AttachmentRef` |
| `GET /api/v1/attachments/{id}` | Host | `200` with staged bytes and attachment headers |
| `POST /api/v1/host/attachments` | Host | `200` with a staged PC-to-phone `AttachmentRef` |
| `GET /api/v1/client/attachments/{id}` | Device JWT | `200` with PC-to-phone file bytes and attachment headers |
| `POST /api/v1/devices/revoke` | Host | `204` after revoking `{"deviceId":"…"}` for that host |
| `GET /ws/host` upgrade | Host | Host WebSocket |
| `GET /ws/client` upgrade | Device JWT | Client WebSocket |

`pair/create` accepts `{"hostId":"host-…","hostName":"Office PC"}`. The optional `X-AGY-Host-Name` also supplies an ASCII name on WebSocket enrollment. The JSON name supports Unicode. `pairCode` is a six-character string and preserves leading zeroes. `pairToken` is a cryptographically random URL-safe string. Both identify the same one-time pairing and expire after five minutes. Claiming either consumes both. A new pairing replaces an existing unclaimed pairing for that host. Short-code attempts are limited to 20 per minute per TCP peer and 120 per minute relay-wide. With Caddy, short-code requests share the proxy peer limit. QR token claims remain available during that limit.

The `qr` object uses the following shape.

```json
{
  "v": 1,
  "relayUrl": "https://relay.example.com",
  "pairToken": "URL_SAFE_PAIR_TOKEN",
  "hostId": "host-example",
  "hostName": "Office PC",
  "expiresAt": "2026-12-06T08:05:00Z"
}
```

The scanned text is `agy-pair://v1?relayUrl=…&pairToken=…&hostId=…&hostName=…&expiresAt=…&e2eeKey=…`. Bridge adds `e2eeKey` and the local PC name to its own QR. The Relay-issued QR above contains routing data only. Android sends the pairing credential and device label to `/api/v1/pair/claim`, then checks that the returned host and socket origin match the QR. Manual pairing accepts the full private URI, or the origin, pairing code, and optional E2EE key.

If the bridge is configured with a TLS pin, it adds `tlsPin` to the QR URI and the JSON payload. The pin is `sha256/` followed by the standard Base64 encoding of the SHA-256 digest of the leaf certificate's DER SubjectPublicKeyInfo. The bridge and Android verify the pin, the certificate validity dates, and the SAN for the requested hostname or IP. Android keeps the pin with the encrypted paired host profile and uses it for both HTTPS and WSS. The loopback bridge API exposes pairing status and the QR through `GET /api/status` and rotates the code with `POST /api/pair/rotate`. These local endpoints do not expose the relay enrollment key.

The relay signs a device JWT using HS256, with audience `androidagy-mobile`, `sub` equal to the device ID, `hostId`, `iat`, and `exp`. A token lasts 365 days. REST and WebSocket authentication check the signature, dates, host binding, and current device record. Store the JWT in Keystore-backed Android storage and send it only in the Authorization header. Keep `relay.json` across restarts. It contains host and device records, pairing state, and the generated signing key. `AGY_RELAY_SIGNING_KEY` can supply a separate stable signing secret of at least 32 bytes. Rotating the effective signing key or losing the store requires re-pairing. Revocation closes current sockets for the device. After revocation or expiration, claim a new pairing to obtain a new token. Each pairing produces a host-scoped token, so an app paired to multiple PCs stores a token and opens a socket for each host.

## Shared relays and end-to-end encryption

Start a public multi-tenant relay with `agy-relay --open-enrollment --max-hosts 10000`. Add the usual TLS and public-origin flags. Relay prints `agy-relay://v1?url=<origin>&tlsPin=<optional pin>`. Closed relays can include `enroll=<key>` in a private link. The Antigravity PC runs `agy-bridge --relay-link '<link>'` or sets `AGY_RELAY_LINK`. A plain HTTP(S) origin is also accepted. The shareable relay link contains neither a pairing credential nor an E2EE key.

Open enrollment admits up to ten newly registered hosts per source IP per hour. Each host chooses a random credential and changes to an existing host require that credential. The IP is the TCP peer observed by Relay. Behind a reverse proxy, newly enrolled hosts share the proxy's limit. The host cap applies on first registration. Device tokens, replay buffers, and attachment access are scoped to a single host. Open relays route encrypted content frames and accept only the opaque encoding for staged files.

Bridge generates a random 32-byte AES key per persisted host identity. The key is unpadded Base64URL and is available only in the Bridge's private state and local pairing QR. Android stores a separate key for each PC in its Keystore-encrypted host profile. Compare the first eight uppercase hex characters of SHA-256 of the raw key using the local pairing page when verifying the pairing out of band. Treat the QR and private pairing URI as credentials. Upgraded Bridges require encrypted RPCs, so previously paired devices need to scan again.

The outer JSON envelope carries `method: "e2ee.frame"` and `data: {"v":1,"n":"…","ct":"…"}`. The nonce is a fresh random 12-byte value. Both fields use unpadded Base64URL. The ciphertext includes a 16-byte AES-256-GCM tag. The decrypted JSON holds `method`, optional `sessionId`, optional `reqId`, `dir` (`c2h` or `h2c`), and optional `data` and `error`. A request and its response carry the same authenticated `reqId`. The outer ID and sequence number are Relay-controlled and are excluded from the AAD.

- Session bucket for a nonempty ID is `"b_" + base64url(HMAC-SHA256(key, "agy-e2ee-bucket-v1:" + sessionId)[:16])`. A host-wide request uses an empty bucket.
- Frame AAD is the UTF-8 string `agy-e2ee-frame-v1|<hostId>|<envelopeType>|<bucket>`. Receivers check the direction and recompute the bucket. Android also checks the response against the expected request ID and method.
- `events.replay` is a Relay request with the opaque bucket and cursor. Its retained events are encrypted and individually authenticated by Android before application. Relay also sends plaintext host presence and transport failures. Neither is a content response.
- In both directions, attachment bodies contain `AGYE`, version byte `01`, a random 12-byte nonce, and the AES-GCM ciphertext plus tag. AAD is `agy-e2ee-blob-v1|<hostId>|<direction>`. Relay handles the blob as `encrypted.bin` and `application/octet-stream`. The real filename, MIME type, plaintext size, and Base64URL SHA-256 of the ciphertext travel in the encrypted file reference. Receivers verify the digest and GCM tag before exposing the file. Staging allows the encryption overhead in addition to the 20 MiB file limit, with 32 MiB and 16 staged files per host inside the global quota.

Relay can observe credentials it issues or authenticates, message timing, size, and the relationship between opaque routing identifiers. It can delay or drop traffic. It cannot decrypt or forge authenticated content without the host's E2EE key. Bridge keeps a bounded duplicate-request window across socket reconnects in the same process. The static per-host key does not provide forward secrecy after key compromise.

## WebSocket protocol v1

One UTF-8 JSON object per text message, up to 2 MiB. `v` is the integer `1`. `type` is `request`, `response`, or `event`. Fields and values use the following conventions.

| Field | JSON type | Use |
| --- | --- | --- |
| `v` | number | Protocol version |
| `type` | string | Envelope discriminator |
| `id` | string | Required for a request, echoed by its response. Use a unique ID per outstanding command on the socket. Maximum 128 bytes. |
| `method` | string | Command or event name. Maximum 128 bytes for commands. |
| `hostId` | string | Optional on client requests. Defaults to the authenticated host. Present on routed responses and events. |
| `sessionId` | string | Required for session-targeted commands and session events. Maximum 256 bytes. |
| `seq` | number | Relay-assigned cursor on buffered session events. Decode as Kotlin `Long`. |
| `data` | JSON | Method-specific input or successful result. Decode this as `JsonElement` until dispatch. |
| `error` | object | `{"code":"…","message":"…"}` on failed responses. |

These are logical messages before Bridge and Android apply the encrypted framing.

```json
{"v":1,"type":"request","id":"a42","method":"sessions.send","hostId":"host-example","sessionId":"session-example","data":{"text":"Summarize this repository"}}
```

```json
{"v":1,"type":"response","id":"a42","method":"sessions.send","hostId":"host-example","sessionId":"session-example","data":{}}
```

The relay assigns an internal correlation ID while forwarding a request, then restores the original `id` on reply. The host executes up to 16 concurrent bridge commands. The relay accepts up to 64 pending commands per device connection and expires unanswered routes after two minutes. Presence uses WebSocket control ping and pong frames. The relay pings every 20 seconds and expects a pong within 60 seconds. OkHttp handles incoming ping control frames and responds automatically. The bridge reconnects with backoff from one to 30 seconds. Android should reconnect on close and reissue read requests as needed. A disconnected write can have reached an engine before the response was lost, so resending a mutation starts another operation.

### Commands

Successful mutations that do not return a summary return `{}`. A send acknowledges submission. The turn's outcome arrives in timeline events.

| `method` | `sessionId` | `data` request | Success `data` |
| --- | --- | --- | --- |
| `host.status` | | Omit | `{host: HostInfo, engines: EngineStatus[]}` |
| `models.list` | | Omit | `{models: ModelInfo[]}`. Uses `agy models` for ACP model IDs and display names. |
| `commands.list` | Optional | `{cwd?}` for an approved pre-creation workspace | `{commands: CommandInfo[]}` for the slash palette |
| `files.list` | Required | `{path?}` for a relative directory | `{root,currentPath,entries:FileEntry[]}` |
| `files.download` | Required | `{path}` for a relative workspace file or an absolute file in an allowed session root | Staged `AttachmentRef` |
| `quota.get` | | Omit | Desktop account quota from the local Language Server. |
| `workspaces.list` | | Omit | `{workspaces: [{path,name}]}` from configured PC workspaces |
| `projects.list` | | Omit | `{projects: ProjectInfo[]}` merged by workspace path |
| `sessions.list` | | Omit | `{sessions: SessionSummary[], engines: EngineStatus[]}` with one entry per conversation ID. |
| `sessions.create` | | `{engine?,title?,cwd?,model?,mode?,effort?,approvalPolicy?,projectId?,environmentId?,prompt?,attachments?}` | `SessionSummary`. A combined create and send can return `initialPromptError` with the created session ID. |
| `sessions.get` | Required | `{historyLimit?}`. Default 100, maximum 512. | `{session: SessionSummary, history: TimelineEvent[], historyTruncated?}` |
| `sessions.watch` | Required | `{historyLimit?}` | Same merged snapshot and history as `sessions.get`. Live events continue over the existing WebSocket. |
| `sessions.send` | Required | `{text,attachments?}`. Use an empty `text` for an attachment-only message. | `{}` |
| `sessions.cancel` | Required | Omit | `{}` |
| `sessions.update` | Required | ACP `{title?,model?,mode?,effort?,approvalPolicy?}` or Desktop `{title?,archived?}` | `SessionSummary` |
| `sessions.delete` | Required | Omit | `{}` |
| `sessions.set_approval_policy` | Required | `{approvalPolicy}` | `SessionSummary` for ACP |
| `permission.respond` | Required | `{permissionId,decision}` | `{}` for an active ACP permission |
| `events.replay` | Required | `{afterSeq}` | `{events: Envelope[],oldestSeq,latestSeq,gap}` |

`HostInfo` has `id`, `name`, `online`, optional `lastSeen`, and `mode` (`direct` or `relay`). `EngineStatus` has `engine`, `available`, and optional `detail`. `ModelInfo` has `id`, `name`, and `engine`. `SessionSummary` has `id`, `engine` (`acp` or `desktop`), `status`, and optional `title`, `cwd`, `model`, `mode`, `effort`, `approvalPolicy`, `projectId`, `projectName`, `archived`, `createdAt`, and `updatedAt`. Times use RFC 3339. Bridge status values include `idle`, `running`, `error`, and `deleted`. An unrecognized Desktop run state can be retained in the event's `data`. `sessions.get` returns the newest requested history that fits in the frame budget. `historyTruncated` signals older requested events were omitted due to the size limit.

### Projects

`ProjectInfo` has `id`, `name`, optional `path`, `engine`, and `sessionCount`. The catalogue combines Desktop projects and host workspaces by normalized path. A Desktop project ID takes precedence when both records describe the same path. An unpaired ACP workspace uses the cleaned host CWD as its project ID, lowercased on Windows. `path` preserves the original host path for display and session creation. The session's `projectPath` can retain the Desktop folder separately from its exact ACP `cwd`. Sessions without a project or workspace grouping appear under **未分组**.

### Attachments

Upload each file with `POST /api/v1/attachments` and the device's Bearer JWT. E2EE clients send the opaque blob in the raw request body. Closed relays also support legacy multipart uploads with one `file` part, or a raw body with `X-AGY-Filename` and `X-AGY-Mime` (or `Content-Type`). The Relay returns a reference to what it staged:

```json
{"id":"opaque-id","name":"build log.txt","mimeType":"text/plain","size":4812,"kind":"file"}
```

`AttachmentRef` contains `id`, `name`, `mimeType`, `size` in bytes, `kind` (`image` or `file`), and optional `localPath`. E2EE clients use the opaque HTTP blob and encrypted reference described above. The file limit is 20 MiB and an oversized body returns HTTP `413` with `payload_too_large`. Staging uses memory for up to five minutes and is limited to 128 MiB and 256 slots per relay. A full queue returns HTTP `503` with `busy`. File bytes travel over REST, so the 2 MiB WebSocket limit applies to command metadata.

Send the references in `sessions.send.data.attachments`, or in `sessions.create.data.attachments` alongside the optional `prompt`. The bridge fetches the IDs with `GET /api/v1/attachments/{id}`, its host Bearer credential, and `X-AGY-Host-ID`. A GET for the paired host returns `Content-Disposition`, `Content-Type`, `Content-Length`, and the file bytes. Staging is deleted after a successful transfer. A failed transfer leaves the entry available within its TTL. Missing, expired, consumed, and differently scoped IDs return HTTP `404`. A concurrent download returns HTTP `409`. Android uploads fresh references when retrying a send because the first attempt can consume a staged file before an engine reports failure.

The bridge saves the file under `<cwd>/.androidagy-uploads/<sessionId>/<timestamp>-<name>` when it can use the workspace. Otherwise it saves under `<state-dir>/uploads/<sessionId>/`. The engine receives the saved PC path. The normalized `user_message` carries `data.attachments` with metadata and may include `localPath`. The timeline can display those refs without fetching the original bytes. PC workspace copies remain available to the host after staging expires. These endpoints work the same with a standalone relay and an embedded LAN relay. LAN direct uses cleartext by default. Public relays can use TLS with domain names or [literal IP addresses](#vps-with-a-public-ipv4-address).

### Slash commands

`CommandInfo` contains `name` with its leading slash, `description`, `category` (`builtin`, `plugin`, or `skill`), `source`, and optional `argumentHint`. The bridge combines AGY's built-ins and commands advertised by the live ACP session with slash-enabled `SKILL.md` frontmatter from installed plugin, user, and approved workspace skill folders. Skills that set `disable-slash-command: true` are excluded from discovery. A session ID selects that session's workspace. Before session creation, the palette can supply the selected approved `cwd` or use the bridge's default workspace. Filling or sending a command uses the normal prompt flow.

### PC-to-phone files

`files.list` browses a session workspace using a relative path. An omitted path selects the root. Each entry has `name`, `path`, `isDir`, `size`, `modifiedAt`, and `kind`. `files.download` resolves the requested file under the locally approved workspace or the session's artifact or upload directory. A mobile-supplied ACP `cwd` alone cannot authorize a new workspace. Paths outside those roots, symlinks, and `.androidagy` workspace state are excluded. Downloads are capped at 20 MiB.

To stage the bytes, the bridge sends `POST /api/v1/host/attachments` with its Host Bearer token and `X-AGY-Host-ID`. This accepts one multipart `file` or a raw body with `X-AGY-Filename` and `X-AGY-Mime`. Android downloads with its device Bearer token from `GET /api/v1/client/attachments/{id}` on the paired relay origin. The `AttachmentRef` can include `downloadUrl`. The client uses the fixed authenticated route. A successful download returns `Content-Type` and `Content-Disposition`.

PC-to-phone staging is host-scoped and remains readable for ten minutes, so preview, save, and share can reuse the ID. The relay quota covers both staging directions. These endpoints and commands work in embedded direct mode and standalone relay mode. Android 10 and later saves requested files to `Downloads/AndroidAgy/`. Android 8 and 9 use the app's external downloads directory and Android's content URI chooser for sharing or opening.

### Errors and server events

REST errors returned by the API use `{"error":{"code":"…","message":"…"}}`. Use the code for program flow and the message for support or display.

| Error code | Meaning |
| --- | --- |
| `bad_request` | Invalid fields, envelope, or method payload |
| `unauthorized` | Missing, expired, revoked, or invalid credential |
| `forbidden` | Device token is scoped to a different host |
| `not_found` | Session, permission, or device ID is unknown or no longer active |
| `conflict` | A state conflict prevented the operation |
| `host_offline` | Host connection unavailable or lost before the reply |
| `unavailable` | CLI or Desktop service unavailable |
| `internal` | Storage, I/O, or engine failure |
| `method_not_found` | Unknown bridge command |
| `timeout` | Command exceeded its deadline |
| `unsupported` | Selected engine cannot perform the requested operation |
| `busy` | Active turn, outstanding command limit, or full attachment staging |
| `rate_limited` | Short-code claim limit reached, HTTP 429 with `Retry-After` |
| `payload_too_large` | A message exceeded the WebSocket frame budget or an upload exceeded its size limit |

| Event `method` | `data` | Delivery |
| --- | --- | --- |
| `host.status` | `HostInfo` | On client connection and host presence changes |
| `session.status` | `SessionSummary` or its `id`, `engine`, `status`, `updatedAt` subset | Session operations and run transitions. Merge into the cached summary. |
| `timeline.event` | `TimelineEvent` | Transcript and tool stream, permissions, and turn transitions |

`TimelineEvent` has `type`, `sessionId`, `engine`, and `timestamp`. Optional fields include `text`, `status`, `toolCallId`, `title`, `permissionId`, `decision`, `errorCode`, `stepIndex`, `source`, `model`, `inputTokens`, `outputTokens`, `usage`, and method-specific `data`. Event types are `user_message`, `thought_delta`, `text_delta`, `tool_call`, `tool_update`, `diff`, `status_change`, `usage_update`, `permission_request`, `permission_response`, `error`, and `done`. Render `thought_delta` and `text_delta` in arrival order, update tool cards by `toolCallId`, apply `usage_update` to the live metrics header, and use `done` to finish the active turn. Desktop status notifications carry `data.previousRunState` and `data.runState`. ACP `done` carries the native stop reason when available.

### Model choices and usage

The additive `SessionSummary.availableModels`, `availableEfforts`, and `availableModes` fields report native options for the conversation. The bridge starts `agy acp --stdio --app-data-dir antigravity`, so the existing Desktop conversations and the mobile-created conversations use the same store. Opening an idle conversation lazily resumes it and reads these options. The bridge resolves its exact working directory from `session/list`, then its Desktop project folder or configured default workspace. `sessions.list` does not resume each conversation. `sessions.update` uses `session/set_config_option` for model, effort, and mode, stores approval policy in Bridge state, and updates Desktop annotations for title and archive changes when present. A turn running in Desktop returns `busy` for configuration changes or a new send.

`SessionSummary.usage` contains `latest`, `cumulative`, and `turnCount`. The count covers completed turns with recorded telemetry. `usage_update` and `done` can carry a `UsageMetrics` in the event's `usage` field. Apply live samples without incrementing the cumulative total. Use the completed `session.status` snapshot as the totals authority. Legacy event `inputTokens` and `outputTokens` remain available where the engine reported those counters.

`UsageMetrics` can contain `inputTokens`, `outputTokens`, `cachedReadTokens`, `cachedWriteTokens`, `thoughtTokens`, `totalTokens`, `contextTokens`, `contextWindow`, `cacheHitPercent`, `tokensPerSecond`, and `durationMs`. Final ACP prompt context is fresh input plus cache reads and writes. Live ACP occupancy can come from native `usage_update.used`. Context windows come from a native reported limit for the selected or observed model. Cache hit percent divides cache reads by fresh input plus cache reads when both are known. Throughput divides measured output tokens by elapsed turn time. An interim rate requires measured output tokens and sufficient elapsed time. Missing counters or timings leave the corresponding display empty. Cumulative token counts sum recorded turns and do not sum rates or context windows.

The read-only `quota.get` result has `description` and `groups`. Each group has a `displayName`, optional `description`, and `buckets`. Buckets contain `bucketId`, `displayName`, optional `description`, `window`, `remainingFraction`, `resetTime`, and `disabled`. The Android usage sheet fetches this account-level data on demand for Desktop sessions.

### Reconnect and replay

The relay retains up to 128 events and 512 KiB per session for the 64 most recently active sessions per host. This in-memory buffer survives host and mobile reconnections to the same relay process. Relay `seq` values are monotonic per host and may be sparse. Track the highest applied `seq` **per session**. After reconnect, call `events.replay` for sessions with live views or active turns. `afterSeq: 0` requests the retained window. The server replies with retained envelopes in order. Merge replay with live arrivals by `(hostId, sessionId, seq)`, deduplicate, and advance the cursor after applying the merged events. An active socket can continue receiving live messages while replay is being requested. `gap: true` indicates the requested cursor is outside retained history. Reload the session with `sessions.get` and the visible list with `sessions.list` after a gap. Reconcile transient permission UI with later permission responses and the current turn state. `events.replay` can work while the host is offline.

## Engines

### ACP

The path resolver accepts `agy`, the Windows `agy.cmd` shim, and an executable path. The bridge starts `agy acp --stdio --app-data-dir antigravity`, reads newline-delimited UTF-8 JSON-RPC 2.0 frames, handles both string and numeric correlation IDs, and keeps CLI diagnostics on stderr. Windows child processes run in a kill-on-close Job Object. Unix child processes run in a distinct process group. `--agy-home` can isolate the CLI profile for probes or a separate account.

The installed CLI probe verified ACP protocol version `1` with `initialize` and empty client capabilities. Native methods used by the bridge are:

| Native frame | Use |
| --- | --- |
| `session/new` with `{cwd,mcpServers:[]}` | Returns `sessionId` and advertised config options. `cwd` defaults to the first bridge workspace. |
| `session/load` with `{sessionId,cwd,mcpServers:[]}` | Restores a known session and replays native updates. The bridge stores its session registry in `acp.json`. |
| `session/set_config_option` with `{sessionId,configId,value}` | Sets advertised IDs `model`, `thought_level`, and `mode`. Bridge `effort` maps to `thought_level`. |
| `session/prompt` with `{sessionId,prompt:[{type:"text",text}]}` | Runs one turn and replies with `stopReason` and the reported token breakdown, when available. |
| `session/cancel` notification with `{sessionId}` | Requests cancellation of the active turn. The prompt can return `stopReason:"cancelled"`. |
| `session/update` notification with `{sessionId,update}` | Streams conversation content and tool state. |
| `session/request_permission` server request | Supplies `{sessionId,toolCall,options}` and waits for a response. |
| `session/close` with `{sessionId}` | Closes a loaded session. `sessions.delete` also removes its bridge registry entry. The probed CLI keeps its native archive and rejects `session/delete` as an unknown method. |

`user_message_chunk`, `agent_thought_chunk`, and `agent_message_chunk` map to user, thought, and text events. `tool_call` and `tool_call_update` preserve the native data and tool identity. Native diff content maps to `diff` events. The bridge emits status changes around a prompt and a `done` event for completion, cancellation, or failure. `mode`, `effort`, and `model` values are validated against the selected CLI's advertised config options. The adapter can split a combined model and effort catalog ID into the native options. `agy models` supplies catalog entries via tab-separated stdout and progress messages via stderr. When `initialize` advertises `promptCapabilities.image`, images of at most 8 MiB can be sent as ACP `image` blocks with `mimeType` and base64 `data`. The text prompt includes each saved file path, including image paths.

In the live ACP probe, streaming `usage_update` reported `used` and `size`, and the final prompt reply reported `inputTokens`, `outputTokens`, `cachedReadTokens`, `cachedWriteTokens`, `thoughtTokens`, and `totalTokens`. The probed intermediate notifications provided no counted output tokens. ACP therefore reports the live context in that build and derives throughput once it has the final output count. The bridge stores measured turn footers so history reload can restore them.

#### Approval state machine

```mermaid
stateDiagram-v2
    [*] --> Requested
    Requested --> Approved: auto policy or matching session grant
    Requested --> Waiting: ask policy
    Waiting --> Approved: allow_once or allow_session
    Waiting --> Approved: policy switched to auto
    Waiting --> Denied: deny
    Waiting --> Cancelled: turn cancelled or two-minute expiry
    Approved --> [*]
    Denied --> [*]
    Cancelled --> [*]
```

ACP sessions default to `ask`. The CLI's mode and settings determine which actions require an ACP permission request. The bridge publishes `permission_request` with a fresh `permissionId` and the native tool call and options. The first valid `permission.respond` for that ID resolves it. `allow_once` selects the native `allow_once` option. `allow_session` also remembers the exact tool identity and structured input in memory for that session. A tool request without an identifiable action can be allowed once. `deny` selects the native rejection option, or returns `cancelled` when no rejection option is available. The observed CLI offered IDs `allow` and `deny` with kinds `allow_once` and `reject_once`. The response mirrors the request ID, for example `{"outcome":{"outcome":"selected","optionId":"deny"}}` inside the JSON-RPC result. Cancellation and expiry return `{"outcome":{"outcome":"cancelled"}}`.

With `auto`, requests use a native allow-once option as they arrive and emit a `permission_response` with the reason. Changing a session from `ask` to `auto` resolves current pending requests under the new policy. Session grants are cleared on bridge restart. A duplicate, expired, or cancelled approval ID returns `not_found`. Desktop manages its own approvals in the Desktop application.

### Desktop

On Windows the profile resolves under `%USERPROFILE%`. On other platforms it uses the current user's home. `--desktop-home` accepts a different profile root. The bridge scans `.gemini/antigravity/daemon/hub_*.json` by modification time, newest first. It reads `pid`, `httpPort`, `lsVersion`, and `csrfToken`, checks the process, and performs a loopback `ListConversations` probe on `httpPort`. Calls use `POST`, `Content-Type: application/json`, `Connect-Protocol-Version: 1`, and `x-antigravity-csrf-token`.

| Path suffix | Request | Response |
| --- | --- | --- |
| `/product.v1.ConversationService/ListConversations` | `{pageSize:50,includeArchived:false,pageToken?}` | `{conversations,nextPageToken?}` |
| `/product.v1.ConversationService/GetConversation` | `{conversationId}` | Conversation object |
| `/product.v1.ConversationService/CreateConversation` | `{title?,model?,projectId?,environmentId?}` | `{conversation}` |
| `/product.v1.ConversationService/UpdateConversation` | `{conversationId,annotations:{title?,archived?}}` | Conversation object |
| `/product.v1.ConversationService/DeleteConversation` | `{conversationId}` | Empty JSON result |
| `/exa.language_server_pb.LanguageServerService/SendUserCascadeMessage` | `{cascadeId,items:[{text}],media?:[{mimeType,inlineData,displayName}]}` | Connect JSON result |
| `/exa.language_server_pb.LanguageServerService/CancelCascadeInvocation` | `{cascadeId}` | Connect JSON result |
| `/exa.language_server_pb.LanguageServerService/ListProjects` | `{}` | `{projectIds}` |
| `/exa.language_server_pb.LanguageServerService/ReadProjects` | `{ids}` | `{projects}`, including `id`, `name`, and `projectResources.resources[].folderUri` |
| `/exa.language_server_pb.LanguageServerService/GetAvailableModels` | `{}` | `{response:{models}}` with per-model descriptors including `maxTokens` where available |
| `/exa.language_server_pb.LanguageServerService/RetrieveUserQuotaSummary` | `{}` | `{response:{description,groups}}` |

Desktop supplies project metadata, titles, archive state, and GUI run state for the shared conversation IDs. The bridge resolves projects through `ListProjects` and `ReadProjects` and decodes local `file:` folder resources into host paths. New tasks and Android prompts use ACP, with Desktop sending available as a fallback when the ACP CLI is unavailable. Cancellation goes to the engine that owns the current turn. The bridge polls conversations approximately every 600 ms and incrementally reads `.gemini/antigravity/brain/<conversationId>/.system_generated/logs/transcript.jsonl`. `sessions.get` and `sessions.watch` merge that transcript with ACP history. For an ACP-owned turn, the watcher advances its cursor through the matching Desktop writes while the ACP stream supplies live events. For a GUI-owned turn, the watcher publishes new transcript steps and run-state transitions through the same stream.

The live Desktop transcript probe found `input_tokens`, `cache_read_tokens`, `output_tokens`, and `created_at`. The parser also accepts `cache_write_tokens`, `thought_tokens`, and `total_tokens` when reported. Planner calls contribute to turn totals. Checkpoint rows are cumulative and adding them again would double-count usage. Throughput uses the monitor's observed run timing and counted output for the same turn. A historical transcript with step timestamps alone leaves turn throughput unavailable. Context limits come from the exact model's `maxTokens` descriptor in `GetAvailableModels`.

## Build and operate

### Windows and LAN direct

Install Go 1.24 or newer and ensure `agy` is signed in and on PATH. Launch Antigravity Desktop to enable its engine. From the repository root run:

```powershell
.\scripts\build-backend.ps1
.\scripts\start-direct.ps1
```

Open `http://127.0.0.1:8788/pair` on the PC and scan the displayed QR on Android once both devices are on the same LAN. Allow the bridge's TCP port on the Windows private network profile if the firewall prompts. To publish a specific workspace or advertised origin, set `-Workspace` or `-PublicUrl` on `start-direct.ps1`. Running the binary directly exposes additional options such as repeatable `--workspace`, `--agy`, `--desktop-home`, and `--state-dir`. Reuse the state directory so existing pairings and ACP session IDs remain recognized.

### Windows native encrypted relay

On a reachable Windows host, run the following command with the actual IP or DNS name in place of the documentation address.

~~~powershell
.\deploy\windows\start-relay.ps1 -PublicHost 203.0.113.42 -OpenFirewall -WriteBridgeConfig .\.androidagy\vps.json
~~~

The launcher starts HTTPS on TCP 443 by default and creates an ECDSA P-256 key and a self-signed leaf valid for ten years. Pass `--tls-san` to the binary to add comma-separated DNS names or IPs to those derived from `--public-url`. Use `--tls-cert` and `--tls-key` together to use a supplied certificate and key. Both support TLS 1.3 and set TLS 1.2 as the minimum. HTTPS supports HTTP/2 and HTTP/1.1, and WSS upgrades use HTTP/1.1. When TLS flags are omitted, the relay serves HTTP for deployments with a separate TLS proxy.

The self-signed certificate and key live under `<state-dir>/tls/`. A valid pair that covers the required SANs is reused across restarts. The active leaf's pin is printed at startup and written to `<state-dir>/tls/pin.txt`. If an enrollment key is unset, `--auto-enrollment-key` creates or reuses `<state-dir>/enrollment.key`. Preserve the state directory and protect its keys. Copy the explicitly generated Bridge configuration to `.androidagy/vps.json` on the Antigravity PC through a trusted channel, then run `.scriptsstart-vps.ps1` and pair through the local QR page. If the server key changes, update the bridge pin and re-pair the phone with the new QR.

See the [Windows native deployment guide](../deploy/windows/README.md) for scheduled startup, network settings, and migration.

### VPS with Docker Compose and Caddy

Point the relay DNS name at the VPS and allow inbound TCP 80 and 443. Set `AGY_RELAY_DOMAIN` to the hostname and `AGY_RELAY_ENROLLMENT_KEY` to a strong random secret, for example a value produced by `openssl rand -hex 32`. Deploy from the repository root:

```sh
docker compose -f deploy/linux/docker-compose.yml up -d --build
curl --fail https://relay.example.com/api/v1/health
```

The relay listens inside the Compose network and Caddy manages TLS and WebSocket upgrades. The `relay_data` volume holds the relay store. Keep that volume and the Caddy volumes across upgrades. [Caddy reverse proxy documentation](https://caddyserver.com/docs/caddyfile/directives/reverse_proxy)

On the PC set the same enrollment key as `AGY_RELAY_ENROLLMENT_KEY` for first registration and start:

```powershell
.\bin\agy-bridge.exe --mode relay --relay wss://relay.example.com/ws/host --workspace 'C:\path\to\your-project'
```

Once registered, the local host credential is sufficient for reconnects. The pairing page and terminal QR advertise the VPS origin. The VPS relay can stay running when the PC is offline. Android sees the PC come online when the bridge reconnects.

### VPS with a Linux binary and systemd

The build script produces `bin/agy-relay-linux-amd64`. The equivalent cross-build from a POSIX build shell is:

```sh
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o bin/agy-relay-linux-amd64 ./cmd/relay
```

Copy the binary and install the service on the VPS:

```sh
sudo install -m 0755 bin/agy-relay-linux-amd64 /usr/local/bin/agy-relay
sudo install -m 0644 deploy/linux/agy-relay.service /etc/systemd/system/agy-relay.service
sudo install -m 0600 /dev/null /etc/agy-relay.env
sudoedit /etc/agy-relay.env
```

Put `AGY_RELAY_PUBLIC_URL=https://relay.example.com` and `AGY_RELAY_ENROLLMENT_KEY=<random secret>` in that file. The unit binds `127.0.0.1:8787` and stores state in `/var/lib/agy-relay`. Install `deploy/linux/Caddyfile` as the active Caddy configuration and give the Caddy service `AGY_RELAY_DOMAIN=relay.example.com`. Its default upstream is `127.0.0.1:8787`.

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now agy-relay
sudo systemctl restart caddy
curl --fail https://relay.example.com/api/v1/health
```

Back up the relay and bridge state privately. The relay can restart independently of the bridge. The device tokens and host records persist, while clients recover their visible sessions through the replay and history flow.

### VPS with a public IPv4 address

The Linux relay accepts the same TLS flags as the Windows binary. Replace the documentation address with your reachable IPv4 address and open the advertised TCP port.

```sh
./agy-relay-linux-amd64 --listen 0.0.0.0:8787 --public-url https://203.0.113.42:8787 \
  --state-dir ./relay-state --tls-self-signed --auto-enrollment-key \
  --write-bridge-config ./bridge-vps.json
```

Transfer `bridge-vps.json` privately to the Antigravity PC as `.androidagy/vps.json`. The bridge reads `relayWs`, `enrollmentKey`, and `tlsPin` from that file and includes the pin in the pairing QR.

```powershell
.\scripts\start-vps.ps1 -Workspace 'C:\path\to\your-project'
```

Android accepts paired HTTP/WS origins for literal IPv4, localhost, and local IPv6. Domain-based public origins require HTTPS/WSS. The origin returned by pairing must match the protocol clients can use to reach the relay. HTTP/WS exposes device credentials in transit while E2EE protects the content.

## Local verification

The ACP test uses an isolated CLI profile when the installed executable is discoverable. The standalone ACP probe `node internal/bridge/acp/testdata/probe.cjs` exercises live stdin/stdout framing, prompts, cancellation, and permission denial. Desktop live tests inspect existing data and verify mutation routes without mutating conversations. Mock tests exercise successful mutation POSTs and Desktop run transitions.

```powershell
. .\scripts\use-backend-env.ps1
$env:AGY_LIVE_DESKTOP = '1'
go test ./... -v
```

To include the binary smoke test, build first, then set `AGY_BACKEND_SMOKE=1` and point `AGY_SMOKE_CLI` at the installed `agy.exe`. Both smoke modes use an isolated ACP home. To additionally exercise the real shared store, set `AGY_SHARED_SMOKE=1`. That test creates its own disposable conversation, verifies shared-store resume, configuration, and one live timeline, then deletes that conversation with `DeleteConversation`. Existing conversations are used only as read-only catalogue or history fixtures. The Android build tests the Kotlin client's live configuration updates, command discovery, file downloads, and attachment-only `sessions.send` with an isolated ACP home.

```powershell
.\scripts\build-backend.ps1
$env:AGY_BACKEND_SMOKE = '1'
$env:AGY_SMOKE_CLI = Join-Path $env:LOCALAPPDATA 'agy\bin\agy.exe'
go test ./internal/bridge/service -run '^TestBackendSmoke$' -v -count=1
```
