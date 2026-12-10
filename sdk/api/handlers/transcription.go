package handlers

import (
	"errors"
	"net/http"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/constant"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/interfaces"
)

func privateExecutionMetadata(exit string, opts modelExecutionOptions) bool {
	return exit == constant.TranscriptionProtocol || opts.Path == constant.TranscriptionPath || constant.IsTranscriptionModel(opts.AuthSelectionModel)
}

func rejectTranscription(protocol, model, alt string, reserved ...bool) *interfaces.ErrorMessage {
	if constant.IsTranscriptionExecution(protocol, model, alt) || (len(reserved) > 0 && reserved[0]) {
		return &interfaces.ErrorMessage{StatusCode: http.StatusBadRequest, Error: errors.New("dictation requires POST /v1/audio/transcriptions")}
	}
	return nil
}
