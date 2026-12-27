package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

func TestTranscriptionHTTP2ResetDoesNotReplay(t *testing.T) {
	for _, code := range []http2.ErrCode{http2.ErrCodeRefusedStream, http2.ErrCodeProtocol} {
		for _, early := range []bool{true, false} {
			name := code.String()
			if early {
				name += "/headers"
			} else {
				name += "/uploaded"
			}
			t.Run(name, func(t *testing.T) {
				var streams, resets, uploaded atomic.Int32
				var rewindable atomic.Bool
				peer := httptest.NewUnstartedServer(nil)
				peer.EnableHTTP2 = true
				peer.Config.TLSNextProto = map[string]func(*http.Server, *tls.Conn, http.Handler){
					"h2": func(_ *http.Server, conn *tls.Conn, _ http.Handler) {
						defer conn.Close()
						preface := make([]byte, len(http2.ClientPreface))
						if _, err := io.ReadFull(conn, preface); err != nil || string(preface) != http2.ClientPreface {
							return
						}
						fr := http2.NewFramer(conn, conn)
						if fr.WriteSettings() != nil {
							return
						}
						ordinal := map[uint32]int32{}
						finish := func(id uint32) error {
							if ordinal[id] == 1 {
								resets.Add(1)
								return fr.WriteRSTStream(id, code)
							}
							// Make a replay succeed, so the old handler fails promptly
							// instead of entering the transport's exponential backoff.
							var block bytes.Buffer
							enc := hpack.NewEncoder(&block)
							if err := enc.WriteField(hpack.HeaderField{Name: ":status", Value: "200"}); err != nil {
								return err
							}
							if err := fr.WriteHeaders(http2.HeadersFrameParam{StreamID: id, BlockFragment: block.Bytes(), EndHeaders: true}); err != nil {
								return err
							}
							return fr.WriteData(id, true, []byte(`{"text":"unexpected replay"}`))
						}
						for {
							frame, err := fr.ReadFrame()
							if err != nil {
								return
							}
							switch f := frame.(type) {
							case *http2.SettingsFrame:
								if !f.IsAck() && fr.WriteSettingsAck() != nil {
									return
								}
							case *http2.HeadersFrame:
								ordinal[f.StreamID] = streams.Add(1)
								if early || f.StreamEnded() {
									if finish(f.StreamID) != nil {
										return
									}
								}
							case *http2.DataFrame:
								if ordinal[f.StreamID] == 1 {
									uploaded.Add(int32(len(f.Data())))
								}
								if !early && f.StreamEnded() && finish(f.StreamID) != nil {
									return
								}
							}
						}
					},
				}
				peer.StartTLS()
				t.Cleanup(peer.Close)
				transport := peer.Client().Transport.(*http.Transport).Clone()
				transport.Proxy = nil
				transport.ForceAttemptHTTP2 = true
				transport.TLSClientConfig.ServerName = "127.0.0.1"
				transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, network, peer.Listener.Addr().String())
				}
				old := http.DefaultTransport
				http.DefaultTransport = codexSearchSIWCTransport(func(r *http.Request) (*http.Response, error) {
					rewindable.Store(r.GetBody != nil)
					if r.Method != http.MethodPost || r.URL.String() != "https://chatgpt.com/backend-api/transcribe" || r.ContentLength <= 0 {
						t.Error("unexpected upstream envelope")
					}
					return transport.RoundTrip(r)
				})
				t.Cleanup(func() { http.DefaultTransport = old; transport.CloseIdleConnections() })
				cfg := &config.Config{}
				cfg.Codex.AudioTranscriptionEnabled = true
				s := dictationServer(t, cfg)
				body, ct := dictationFixture(t, []byte("private-audio"), nil)
				response := httptest.NewRecorder()
				s.Handler().ServeHTTP(response, dictationRequest(t, body, ct))
				if response.Code != 502 || streams.Load() != 1 || resets.Load() != 1 || rewindable.Load() {
					t.Errorf("status=%d streams=%d resets=%d rewindable=%t", response.Code, streams.Load(), resets.Load(), rewindable.Load())
				}
				if !early && uploaded.Load() == 0 {
					t.Error("reset occurred before upload")
				}
			})
		}
	}
}
