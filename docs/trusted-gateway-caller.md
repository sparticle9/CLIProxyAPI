# Trusted gateway caller scope

An authenticated gateway can isolate its callers using a dedicated CPA client
key and an opaque caller identifier. This integration is disabled unless the
server process has `CPA_GATEWAY_TRUSTED_KEY` set to that dedicated key and the
same key is configured in `access.api-keys`. Protect the process environment
like the CPA client key. Do not give the key to ordinary clients or reuse an
existing client key: its holder can select any caller identifier.

For every `/v1` request using the dedicated key, send exactly one
`X-Ghai-Caller` header containing 64 lowercase hexadecimal characters. The
server accepts it only from the built-in inline-key provider with that key in
the Bearer Authorization header, removes it before request execution, and
uses the resulting gateway-qualified caller identity for video ownership,
session-related metadata, and realtime ownership. WebSocket turns reauthenticate
the credential and retain the validated caller identity. The gateway key is
rejected by `/v1/tunnel`, whose key-based realms cannot represent delegated
callers. Other authenticated callers cannot supply the
header. Missing or invalid headers fail closed for the gateway key. Ordinary
keys and requests without this header keep their existing behavior.

The gateway must authenticate its own callers, derive a stable identifier from
the authenticated caller rather than taking the header from the client, and
prevent routing to a CPA instance that has not enabled and verified this
contract. Files remain bound to the CPA instance and expire normally; this
feature does not replicate data, enforce gateway-side model authorization, or
make an upstream WebSocket connection available through an intermediary.
