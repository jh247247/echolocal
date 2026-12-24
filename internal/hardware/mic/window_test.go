package mic

import (
	"errors"
	"testing"
	"time"

	"github.com/ygelfand/libcountertop/pkg/audio/capture"
)

func TestWakeWindowExcludesPrivateAudio(t *testing.T) {
	s := &Source{History: capture.NewHistory(Rate, 5*time.Second), listeners: map[int]*listener{}}
	_, stop := s.Listen("wake")
	defer stop()
	_, stopSpeech := s.Listen("speech")
	defer stopSpeech()
	_, stopVisuals := s.ListenUnleveled("visuals")
	defer stopVisuals()
	for _, name := range []string{"turn", "broadcast", "call", "rtsp", "doorbell"} {
		_, end := s.Listen(name)
		s.Add(make([]int16, 5*Rate))
		if _, err := s.WakeWindow(time.Now(), 4*time.Second, 0); !errors.Is(err, capture.ErrGone) {
			t.Fatalf("captured during %s", name)
		}
		end()
		s.Add(make([]int16, 3*Rate))
		if _, err := s.WakeWindow(time.Now(), 4*time.Second, 0); !errors.Is(err, capture.ErrGone) {
			t.Fatalf("included trailing %s audio", name)
		}
		s.Add(make([]int16, 2*Rate))
		if _, err := s.WakeWindow(time.Now(), 4*time.Second, 0); err != nil {
			t.Fatalf("fresh window after %s: %v", name, err)
		}
	}
}
