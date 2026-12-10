package executor

import "github.com/router-for-me/CLIProxyAPI/v8/internal/constant"

// ReservedTranscription rejects media dispatch through generic executors, including plugin-supplied metadata.
func (o Options) ReservedTranscription(req Request) bool {
	return constant.IsTranscriptionExecution(o.SourceFormat.String(), req.Model, o.Alt) ||
		o.Metadata[RequestPathMetadataKey] == constant.TranscriptionPath ||
		o.ResponseFormat.String() == constant.TranscriptionProtocol
}
