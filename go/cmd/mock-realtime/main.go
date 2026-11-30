// Command mock-realtime stands in for a realtime model API so that live-bridge
// can be tried without an API key. It accepts the Gemini Live message shapes,
// answers setup with setupComplete, and for every frame it receives replies
// with what it can read from the frame: the capture time in the reference
// test pattern's barcode, and how long the frame took to arrive. It is not a
// model and does not look at anything else in the picture.
package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"image/jpeg"
	"log"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/yophon/mcp-ext-live/go/media"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:9000", "listen address; the endpoint is ws://<addr>/ws")
	flag.Parse()
	http.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		c.SetReadLimit(16 << 20)
		ctx := r.Context()
		audio, texts := 0, 0
		for {
			_, msg, err := c.Read(ctx)
			if err != nil {
				log.Printf("connection closed: %d bytes of audio, %d text messages", audio, texts)
				return
			}
			var in struct {
				Setup         *struct{ Model string } `json:"setup"`
				RealtimeInput *struct {
					Video *struct{ Data, MimeType string } `json:"video"`
					Audio *struct{ Data, MimeType string } `json:"audio"`
					Text  *string                          `json:"text"`
				} `json:"realtimeInput"`
			}
			if json.Unmarshal(msg, &in) != nil {
				continue
			}
			reply := func(text string) {
				b, _ := json.Marshal(map[string]any{"serverContent": map[string]any{
					"modelTurn": map[string]any{"parts": []map[string]string{{"text": text}}}, "turnComplete": true}})
				_ = c.Write(ctx, websocket.MessageText, b)
			}
			switch {
			case in.Setup != nil:
				log.Printf("setup for %s", in.Setup.Model)
				_ = c.Write(ctx, websocket.MessageText, []byte(`{"setupComplete":{}}`))
			case in.RealtimeInput != nil && in.RealtimeInput.Video != nil:
				b, _ := base64.StdEncoding.DecodeString(in.RealtimeInput.Video.Data)
				img, err := jpeg.Decode(bytes.NewReader(b))
				if err != nil {
					reply("(mock) received a frame that is not a JPEG\n")
					continue
				}
				if ms, ok := media.DecodeBarcode(img); ok {
					reply(fmt.Sprintf("(mock) frame %dx%d captured at %s, arrived %v later\n", img.Bounds().Dx(), img.Bounds().Dy(),
						time.UnixMilli(ms).UTC().Format("15:04:05.000"), time.Since(time.UnixMilli(ms)).Round(time.Millisecond)))
				} else {
					reply(fmt.Sprintf("(mock) frame %dx%d without a test pattern barcode\n", img.Bounds().Dx(), img.Bounds().Dy()))
				}
			case in.RealtimeInput != nil && in.RealtimeInput.Audio != nil:
				b, _ := base64.StdEncoding.DecodeString(in.RealtimeInput.Audio.Data)
				audio += len(b)
			case in.RealtimeInput != nil && in.RealtimeInput.Text != nil:
				texts++
			}
		}
	})
	log.Printf("mock realtime endpoint: ws://%s/ws", *addr)
	log.Fatal(http.ListenAndServe(*addr, nil))
}
