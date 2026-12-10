package registry

import "github.com/router-for-me/CLIProxyAPI/v8/internal/constant"

// ClientHasModelType checks this credential's exact published route, not an alias or another provider's model.
func (r *ModelRegistry) ClientHasModelType(clientID, modelID, modelType string) bool {
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	info := r.clientModelInfos[clientID][modelID]
	return info != nil && info.Type == modelType
}

func isTranscriptionModelInfo(model *ModelInfo) bool {
	return model != nil && (model.Type == constant.TranscriptionProtocol || constant.IsTranscriptionModel(model.ID))
}
