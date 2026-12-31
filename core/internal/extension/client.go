package extension

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/logging"
)

const (
	EventRequest = "core.request"
)

// Handshake is the single JSON object Neutralino writes to extension stdin.
// Token fields must never be logged.
type Handshake struct {
	NLPort         string `json:"nlPort"`
	NLToken        string `json:"nlToken"`
	NLConnectToken string `json:"nlConnectToken"`
	NLExtensionID  string `json:"nlExtensionId"`
}

func ReadHandshake(r io.Reader) (Handshake, error) {
	var hs Handshake
	dec := json.NewDecoder(io.LimitReader(r, 1<<20))
	if err := dec.Decode(&hs); err != nil {
		return hs, fmt.Errorf("decode extension handshake: %w", err)
	}
	if hs.NLPort == "" || hs.NLToken == "" || hs.NLConnectToken == "" || hs.NLExtensionID == "" {
		return hs, errors.New("extension handshake is missing required fields")
	}
	return hs, nil
}

type incoming struct {
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Event  string          `json:"event"`
	Data   json.RawMessage `json:"data"`
}

type outgoing struct {
	ID          string   `json:"id"`
	Method      string   `json:"method"`
	AccessToken string   `json:"accessToken"`
	Data        outEvent `json:"data"`
}

type outEvent struct {
	Event string `json:"event"`
	Data  any    `json:"data"`
}

// DispatchHandler is called for every event Neutralino dispatches to the extension.
// Implementations that perform slow work must return quickly and do that work in a goroutine.
type DispatchHandler func(event string, data json.RawMessage)

type Client struct {
	hs      Handshake
	conn    *websocket.Conn
	writeMu sync.Mutex
	handler DispatchHandler
}

// Dial connects to the Neutralino extension WebSocket using the handshake credentials.
func Dial(ctx context.Context, hs Handshake, handler DispatchHandler) (*Client, error) {
	host := net.JoinHostPort("127.0.0.1", hs.NLPort)
	u := url.URL{
		Scheme: "ws",
		Host:   host,
		Path:   "/",
		RawQuery: url.Values{
			"extensionId":  {hs.NLExtensionID},
			"connectToken": {hs.NLConnectToken},
		}.Encode(),
	}

	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	// The extension only talks to the local Neutralino server, never through a proxy.
	httpClient := &http.Client{Transport: &http.Transport{Proxy: nil}}
	conn, _, err := websocket.Dial(dialCtx, u.String(), &websocket.DialOptions{HTTPClient: httpClient})
	if err != nil {
		// Do not include the URL in the error: it contains the connect token.
		return nil, errors.New("connect to Neutralino extension socket failed")
	}
	conn.SetReadLimit(64 << 20) // 64 MB — large notes, recordings, and TTS assets
	return &Client{hs: hs, conn: conn, handler: handler}, nil
}

// ReadLoop blocks until the WebSocket closes or ctx is cancelled.
func (c *Client) ReadLoop(ctx context.Context) error {
	for {
		typ, data, err := c.conn.Read(ctx)
		if err != nil {
			return err
		}
		if typ != websocket.MessageText {
			continue
		}
		var msg incoming
		if err := json.Unmarshal(data, &msg); err != nil {
			// Ignore malformed frames; never log raw frames (they may contain request data).
			continue
		}
		if msg.Event != "" {
			if c.handler != nil {
				c.handler(msg.Event, msg.Data)
			}
			continue
		}
		// Responses to native calls made by the extension (for example
		// app.broadcast). Surface rejections such as a missing nativeAllowList
		// entry so a blocked broadcast never fails silently.
		if msg.ID != "" {
			var reply struct {
				Error *struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(msg.Data, &reply); err == nil && reply.Error != nil {
				logging.Warn("native call rejected id=%s code=%s message=%s", msg.ID, reply.Error.Code, reply.Error.Message)
			}
		}
	}
}

// Respond broadcasts a core.response event to the UI.
func (c *Client) Respond(resp ipc.Response) error {
	return c.broadcast("core.response", resp)
}

// Emit broadcasts a core.event to the UI.
func (c *Client) Emit(event string, payload any) error {
	return c.broadcast("core.event", ipc.Event{Event: event, Payload: payload})
}

func (c *Client) broadcast(event string, data any) error {
	packet := outgoing{
		ID:          uuid.NewString(),
		Method:      "app.broadcast",
		AccessToken: c.hs.NLToken,
		Data:        outEvent{Event: event, Data: data},
	}
	raw, err := json.Marshal(packet)
	if err != nil {
		return fmt.Errorf("encode broadcast: %w", err)
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.conn.Write(ctx, websocket.MessageText, raw); err != nil {
		return fmt.Errorf("write broadcast: %w", err)
	}
	return nil
}

func (c *Client) Close() {
	_ = c.conn.Close(websocket.StatusNormalClosure, "core shutting down")
}
