package detect

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ygelfand/libcountertop/pkg/inference/wake"

	"github.com/ygelfand/echolocal/internal/hardware/mic"
)

func TestLocalClips(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "clips")
	src := mic.New()
	_, stopWake := src.Listen("wake")
	defer stopWake()
	_, stopSpeech := src.Listen("speech")
	defer stopSpeech()
	c := newWakeClips(dir, src)
	d := wake.Detection{Slot: 1, Score: .5, Cutoff: .7}
	src.Add(make([]int16, 5*mic.Rate))
	d.At = time.Now()
	c.candidate(d, "second")
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stored audio without opt-in")
	}
	c.set(true)
	synctest.Test(t, func(t *testing.T) {
		d.At = time.Now()
		c.candidate(d, "second")
		src.Add(make([]int16, 4*mic.Rate-1))
		src.Add([]int16{123})
		peak := time.Now()
		time.Sleep(800 * time.Millisecond)
		src.Add(make([]int16, mic.Rate*8/10))
		d.At = peak
		c.candidate(d, "second")
		c.candidate(wake.Detection{At: time.Now(), Score: .8, Cutoff: .6}, "first")
		c.candidate(d, "../invalid")
		synctest.Wait()
		c.candidate(wake.Detection{At: time.Now(), Slot: 100, Score: .9, Cutoff: .8}, "stop")
		synctest.Wait()
		if c.wakes.Get() != 1 || c.misses.Get() != 1 {
			t.Fatalf("wakes %v, misses %v", c.wakes.Get(), c.misses.Get())
		}
	})
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 2 || !strings.HasPrefix(files[0].Name(), "nearmiss-") {
		t.Fatalf("unexpected clips: %v, %v", files, err)
	}
	wav, err := os.ReadFile(filepath.Join(dir, files[0].Name()))
	if err != nil || len(wav) != 44+8*mic.Rate || string(wav[:4]) != "RIFF" || binary.LittleEndian.Uint16(wav[len(wav)-2:]) != 123 {
		t.Fatalf("miss must end at the peak, not the decision: %v bytes, %v", len(wav), err)
	}
	for i := range 101 {
		if err := c.save("wake", fmt.Sprintf("wake-2099-%03d.wav", i), []int16{123}); err != nil {
			t.Fatal(err)
		}
	}
	c = newWakeClips(dir, src)
	if !c.keep.Get() || c.wakes.Get() != 100 || c.misses.Get() != 1 {
		t.Fatal("retention or restart lost independent counts")
	}
	if _, err := os.Stat(filepath.Join(dir, "wake-2099-000.wav")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("oldest wake not rotated")
	}
	c.set(false)
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) || newWakeClips(dir, src).keep.Get() {
		t.Fatal("disabled storage survived restart")
	}
}
