package live

import (
	"errors"
	"reflect"
	"testing"
)

var caps = []TrackCapability{
	{ID: "screen", Kind: KindVideo, Direction: Receive, Max: map[string]int{"maxFps": 30, "maxWidth": 1920}},
	{ID: "mic", Kind: KindAudio, Direction: Send, Max: map[string]int{"sampleRate": 48000}},
	{ID: "log", Kind: KindText, Direction: Receive, Reliable: true},
}

// LIVE-REQ-1, LIVE-REQ-2: never above the request or the server's ceiling;
// fewer tracks when the request names fewer.
func TestGrantCeilings(t *testing.T) {
	client := &ClientSettings{Transports: []string{"whep"}, Directions: []Direction{Receive, Send}}
	got, err := Grant(caps, client, &LiveRequest{Tracks: []TrackRequest{{Kind: KindVideo, MaxFps: 10, MaxWidth: 4000}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "screen" {
		t.Fatalf("got %+v", got)
	}
	if want := map[string]int{"maxFps": 10, "maxWidth": 1920}; !reflect.DeepEqual(got[0].Granted, want) {
		t.Errorf("granted %v, want %v", got[0].Granted, want)
	}
}

// A client that cannot send, or cannot handle a kind, gets no such tracks.
func TestGrantRespectsClientSettings(t *testing.T) {
	got, err := Grant(caps, &ClientSettings{Directions: []Direction{Receive}, Kinds: []Kind{KindText}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "log" {
		t.Fatalf("got %+v", got)
	}
	if _, err := Grant(caps, &ClientSettings{Directions: []Direction{Receive}, Kinds: []Kind{KindData}}, nil); !errors.Is(err, ErrNoTracks) {
		t.Errorf("want ErrNoTracks, got %v", err)
	}
}

func TestChooseTransports(t *testing.T) {
	server := []string{TransportWHEP, TransportWHIP}
	both := &ClientSettings{Transports: []string{TransportWHIP, TransportWHEP}}
	if got, _ := ChooseTransports(server, both, nil, false); !reflect.DeepEqual(got, []string{TransportWHEP}) {
		t.Errorf("receive-only session: got %v", got)
	}
	if got, _ := ChooseTransports(server, both, nil, true); !reflect.DeepEqual(got, []string{TransportWHIP}) {
		t.Errorf("session with send tracks: got %v", got)
	}
	if _, err := ChooseTransports(server, &ClientSettings{Transports: []string{"moq"}}, nil, false); !errors.Is(err, ErrNoCommonTransport) {
		t.Errorf("want ErrNoCommonTransport, got %v", err)
	}
}
