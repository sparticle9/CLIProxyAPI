# Codex OAuth compaction

Some Codex OAuth backends return 404 for the standalone Responses compact route.
If the same backend supports the [Responses compaction trigger](https://developers.openai.com/api/docs/guides/compaction#request-compaction-with-an-explicit-trigger),
set `compact_via_responses` to `true` on that credential through the v8
`PATCH /v8/management/credentials/fields` management operation. Omit the field or set it
to `false` to keep the standalone upstream route. API keys and SIWC credentials
always keep their original route.

Clients still send a non-streaming `POST /v1/responses/compact` with the model
and full input window. Remove configuration updates first. Stored conversation
references and `previous_response_id` cannot supply missing history in this mode.

The proxy sends one Responses turn ending in `compaction_trigger`, using the
credential's usual HTTP or HTTP-to-WebSocket transport and handshake fallback.
It does not try the old endpoint first. Only a completed result with an opaque
compaction item is accepted. Pass the entire returned `output` array into the
next Responses request before appending the next user message.
