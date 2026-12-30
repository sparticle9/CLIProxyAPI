# Codex OAuth compaction

Some Codex OAuth backends return 404 for the standalone Responses compact route.
If the same backend supports the [Responses compaction trigger](https://developers.openai.com/api/docs/guides/compaction#request-compaction-with-an-explicit-trigger),
set `compact_via_responses` to `true` on that credential through the v8
`PATCH /v8/management/credentials/fields` management operation. Omit the field or set it
to `false` to keep the standalone upstream route. API keys and SIWC credentials
always keep their original route.

Clients still send a non-streaming `POST /v1/responses/compact` with the model
and the full input window. Before removing `configuration_update` items, save
the latest explicit value of each changed field (`reasoning.effort` and
`text.format`) separately. Keep all other items in order. Stored conversation
references and `previous_response_id` cannot supply missing history in this mode.

The proxy sends one Responses turn ending in `compaction_trigger`, using the
credential's usual HTTP or HTTP-to-WebSocket transport and handshake fallback.
It does not try the old endpoint first. Only a completed result with an opaque
compaction item is accepted. Persistent mode adds its time reminder before the
trigger. Configured payload rules still run last.

Resume on `POST /v1/responses` with the original request-level settings and the
entire returned `output` array in order. If you saved any changes, append one
fresh `configuration_update` with those fields. Supply the tools you still need
in `tools` or append a new developer `additional_tools` item. The summary does
not restore earlier tool declarations. Append the next user message last.
