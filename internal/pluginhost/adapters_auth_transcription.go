package pluginhost

import (
	"net/http"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/constant"
)

func (a *accessAdapter) SupportsBodylessAuthentication() bool { return a != nil && a.omitBody }

func isTranscriptionAuthRequest(r *http.Request) bool {
	return r != nil && r.URL != nil && r.URL.Path == constant.TranscriptionPath
}
