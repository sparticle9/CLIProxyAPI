# Optional Codex completed-file transcription

This overlay is maintained on `feat/audio-transcription-v8.1.13`. Its decoupled patch
series is based on vanilla CPA v8.1.19 (`44c9b4e06f50259502dde8ff106c9614b35180b4`).
The [release workflow](https://github.com/sparticle9/CLIProxyAPI/blob/main/.github/workflows/overlay-candidate.yml)
replays that series onto the selected upstream release. Building or publishing
an image does not activate it on a server or qualify a client integration.

## Enablement and authentication

The endpoint is disabled by default. Enable it explicitly:

```yaml
oauth:
  providers:
    codex:
      audio-transcription-enabled: true
```

`POST /v1/audio/transcriptions` requires the configured CPA client authentication
and an eligible original Codex OAuth credential for the fixed ChatGPT origin.
API-key provider credentials, SIWC credentials and alternate origins are rejected.
Home mode and incompatible plugin or extension middleware fail closed. Reloading
the flag reconciles registration and rechecks enablement after an upload.

This vanilla overlay adds no per-client model groups or entitlements. Do not
apply the historical native fork's group policy to this branch by assumption.
Worker permissions and provider credential ownership remain separate concerns.

## HTTP contract and limits

Send one multipart `file`, optionally with `model`, `language`, `prompt`,
`temperature`, `response_format` and `stream=false`. The operational model is
`codex-audio-transcription`. The endpoint also accepts these compatibility aliases,
following the speech endpoint's alias-to-route pattern:

| Client selector | Fixed route |
| --- | --- |
| `gpt-transcribe` | `codex-audio-transcription` |
| `whisper-1` | `codex-audio-transcription` |
| `gpt-4o-transcribe` | `codex-audio-transcription` |
| `gpt-4o-mini-transcribe` | `codex-audio-transcription` |

All selectors use the same existing Codex OAuth credential selection and canonical
upstream multipart model. The original client selector remains available to
payload rules, which run after normalization. Aliases are request names on this
endpoint, not additional models advertised by `/v1/models`, OpenAI model identities,
or access to a paid OpenAI transcription API. An optional credential namespace on
the canonical name remains scoped to auth selection. JSON returns a string `text`; `text` returns
UTF-8 plain text. Empty transcripts are valid. Streaming, timestamps,
diarization and other fields are rejected.

Inbound limits are 11 MiB for the complete wire body, 10 MiB for the file and
64 KiB for each scalar. At most two transcription requests can be active per
process; additional requests return 429 before reading their bodies. Responses
from the upstream are bounded to 1 MiB. These bounds do not qualify arbitrary
audio codecs or hosted resource capacity.

The route sends one request to the fixed ChatGPT transcription endpoint, with
no retry, redirect following or alternate provider. It uses existing credential
or global proxy configuration without changing either. Client cancellation
propagates through upload and upstream execution. Payload rules run once as
the final business-payload step before transport framing.

## Privacy and qualification

Admission precedes request/error logging and extension middleware. Audio,
filenames, prompts, transcripts and raw upstream error bodies are not logged.
Errors are reduced to safe statuses and error codes. After client authentication
and credential selection, each upstream attempt publishes the ordinary usage
transaction metadata: endpoint, fixed model plus client alias, client/credential
attribution, outcome, status, latency and zero token detail. That usage record
is for transaction visibility, not detailed billing; it still omits the private
content and raw upstream error bodies above. Do not retain those private values
in additional acceptance scripts or receipts.

Synthetic protocol/privacy checks and a successful bounded live backend probe
are distinct from actual Spokenly acceptance. Spokenly must use the intended
custom **Transcribe File** model with fallback and postprocessing disabled, and
the request must be attributed to this candidate. A successful backend probe
alone does not prove the app used it. Publication and deployment require their
own authorization.

Run the full Go suite and server build on the approved remote build host. The
focused race command is `go test -race -run '^TestTranscription'` over the affected
packages; record its package list and exact result in the PR. Preserve stock
baseline failures rather than hiding them or claiming a fully green suite.
