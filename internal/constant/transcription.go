package constant

import "strings"

const (
	TranscriptionPath     = "/v1/audio/transcriptions"
	TranscriptionModel    = "codex-audio-transcription"
	TranscriptionProtocol = "openai-transcription"
)

// The canonical selector may be prefixed by the credential namespace.
func IsTranscriptionModel(model string) bool {
	model, _, _ = strings.Cut(strings.TrimSpace(model), "(")
	if i := strings.LastIndexByte(model, '/'); i >= 0 {
		model = model[i+1:]
	}
	return strings.EqualFold(model, TranscriptionModel)
}

func IsTranscriptionExecution(protocol, model, alt string) bool {
	return IsTranscriptionModel(model) || protocol == TranscriptionProtocol || alt == "audio/transcriptions"
}
