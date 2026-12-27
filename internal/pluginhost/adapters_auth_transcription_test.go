package pluginhost

import (
	"bytes"
	"context"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestTranscriptionFrontendAuthBodyPolicy(t *testing.T) {
	for _, omit := range []bool{false, true} {
		calls := 0
		adapter := newAccessAdapterForTest(New(), "fixture-auth", frontendAuthProviderFunc{identifier: "fixture", authenticate: func(_ context.Context, r pluginapi.FrontendAuthRequest) (pluginapi.FrontendAuthResponse, error) {
			calls++
			if len(r.Body) != 0 || len(r.DecodedBody) != 0 || r.Headers.Get("Authorization") != "Bearer fixture" {
				t.Error("unexpected auth envelope")
			}
			return pluginapi.FrontendAuthResponse{Authenticated: true, Principal: "fixture"}, nil
		}})
		adapter.omitBody = omit
		counter := &countingAuthBodyReader{reader: bytes.NewReader([]byte("private-upload"))}
		r := httptest.NewRequest("POST", "/v1/audio/transcriptions", io.NopCloser(counter))
		r.Header.Set("Authorization", "Bearer fixture")
		r.Header.Set("Content-Type", "application/json")
		res, ae := adapter.Authenticate(t.Context(), r)
		if counter.readBytes != 0 {
			t.Fatal("plugin read private upload")
		}
		if omit {
			if res == nil || ae != nil || calls != 1 {
				t.Fatal("bodyless auth failed")
			}
		} else if res != nil || ae == nil || ae.HTTPStatusCode() != 403 || calls != 0 {
			t.Fatal("body-requiring auth failed open")
		}
	}
}
