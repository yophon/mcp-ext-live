// Command dev-turn runs a minimal TURN server on loopback, for trying the
// draft's relay-only mode (host-chosen TURN, iceTransportPolicy "relay")
// without a real TURN deployment. Not for production use.
package main

import (
	"flag"
	"log"
	"net"
	"strconv"

	"github.com/pion/turn/v4"
)

func main() {
	port := flag.Int("port", 3478, "UDP port")
	user := flag.String("user", "live", "username")
	pass := flag.String("pass", "live-dev", "password")
	realm := "mcp-ext-live.dev"
	flag.Parse()
	conn, err := net.ListenPacket("udp4", "127.0.0.1:"+strconv.Itoa(*port))
	if err != nil {
		log.Fatal(err)
	}
	key := turn.GenerateAuthKey(*user, realm, *pass)
	var relayed int
	s, err := turn.NewServer(turn.ServerConfig{
		Realm: realm,
		AuthHandler: func(username, _ string, src net.Addr) ([]byte, bool) {
			if username != *user {
				return nil, false
			}
			relayed++
			log.Printf("allocation request from %s (%d so far)", src, relayed)
			return key, true
		},
		PacketConnConfigs: []turn.PacketConnConfig{{
			PacketConn:            conn,
			RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{RelayAddress: net.ParseIP("127.0.0.1"), Address: "127.0.0.1"},
		}},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer s.Close()
	log.Printf("TURN server on turn:127.0.0.1:%d (user %s)", *port, *user)
	select {}
}
