package openai

import "github.com/router-for-me/CLIProxyAPI/v8/internal/constant"

func isTranscriptionWebsocketModel(model string) bool {
	return constant.IsTranscriptionModel(model)
}
