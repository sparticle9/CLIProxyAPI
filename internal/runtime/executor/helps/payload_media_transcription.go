package helps

import (
	"bytes"
	"fmt"
	"mime"
	"mime/multipart"
	"net/textproto"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

// ApplyMediaPayloadConfigWithAuth applies payload rules to a multipart/JSON media payload with credential context.
func ApplyMediaPayloadConfigWithAuth(cfg *config.Config, executor, model, protocol string, body []byte, contentType string, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, auths ...*cliproxyauth.Auth) ([]byte, string, error) {
	view, multipartBody, errDecode := mediaPayloadJSON(body, contentType)
	if errDecode != nil {
		return nil, "", errDecode
	}
	original := req.Payload
	if len(opts.OriginalRequest) > 0 {
		original = opts.OriginalRequest
	}
	originalView, _, errOriginal := mediaPayloadJSON(original, opts.Headers.Get("Content-Type"))
	if errOriginal != nil {
		return nil, "", errOriginal
	}
	doc := ojson.NewDoc(view)
	NewPayloadFinalizer(cfg, executor, model, protocol, "", originalView, req, opts, auths...).FinalizeDoc(doc)
	out := doc.Bytes()
	if !multipartBody || bytes.Equal(out, view) {
		return outOrBody(out, body, multipartBody), contentType, nil
	}
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	for key, value := range util.ParseGJSONBytesNoCopy(out).Map() {
		values := []ojson.Result{value}
		if value.IsArray() {
			values = value.Array()
		}
		for _, item := range values {
			if item.IsObject() && item.Get("filename").Exists() {
				data, errData := base64.StdEncoding.DecodeString(item.Get("data").String())
				if errData != nil {
					return nil, "", fmt.Errorf("multipart payload %s: %w", key, errData)
				}
				header := make(textproto.MIMEHeader)
				header.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": key, "filename": item.Get("filename").String()}))
				header.Set("Content-Type", item.Get("content_type").String())
				part, errPart := writer.CreatePart(header)
				if errPart != nil {
					return nil, "", errPart
				}
				if _, errWrite := part.Write(data); errWrite != nil {
					return nil, "", errWrite
				}
			} else if errWrite := writer.WriteField(key, item.String()); errWrite != nil {
				return nil, "", errWrite
			}
		}
	}
	if errClose := writer.Close(); errClose != nil {
		return nil, "", errClose
	}
	return buffer.Bytes(), writer.FormDataContentType(), nil
}
