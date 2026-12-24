package detect

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ygelfand/echolocal/internal/hardware/mic"
	"github.com/ygelfand/libcountertop/pkg/inference/wake"
)

func TestWakeClipAudio(t *testing.T) {
	c := newWakeClips(filepath.Join(t.TempDir(), "clips"), mic.New())
	c.set(true)
	name := "wake-20260101T111600.123Z-s1-first-p0.8100-c0.6000.wav"
	if err := c.save("wake", name, make([]int16, 4*mic.Rate)); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(c.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	p, err := c.page(0)
	if err != nil {
		t.Fatal(err)
	}
	id := p.Clips[0].ID
	c.mistaken(wake.Detection{At: p.Clips[0].At, Slot: 0})
	var got []byte
	for i := range 4 {
		a, err := c.audio(id, i)
		if err != nil || a.ID != id || a.Pages != 4 || a.Page != i || a.MIME != "audio/wav" {
			t.Fatal(i, err)
		}
		part, err := base64.StdEncoding.DecodeString(a.Data)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, part...)
	}
	if !bytes.Equal(want, got) {
		t.Fatal("audio changed across pages")
	}
	for _, page := range []int{-1, 4} {
		if _, err := c.audio(id, page); err == nil {
			t.Fatal("accepted invalid page")
		}
	}
	if _, err := c.audio("../"+name, 0); err == nil {
		t.Fatal("accepted a path")
	}
	c.set(false)
	if _, err := c.audio(id, 0); err == nil {
		t.Fatal("returned audio while disabled")
	}
}

func TestWakeMetadata(t *testing.T) {
	c := newWakeClips(filepath.Join(t.TempDir(), "clips"), mic.New())
	c.set(true)
	at := time.Date(2026, 1, 1, 11, 15, 0, 123000000, time.UTC)
	for i := range 51 {
		name := fmt.Sprintf("wake-%s-s1-first-p0.8100-c0.6000.wav", at.Add(time.Duration(i)*time.Second).Format(clipTime))
		if err := c.save("wake", name, []int16{1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.save("nearmiss", "nearmiss-20260101T111600.123Z-s2-second-p0.5500-c0.7000.wav", []int16{2}); err != nil {
		t.Fatal(err)
	}
	c.mistaken(wake.Detection{At: at, Slot: 0})
	c.mistaken(wake.Detection{At: at.Add(time.Second), Slot: 1})
	p, err := c.page(0)
	if err != nil || p.Pages != 2 || len(p.Clips) != 50 {
		t.Fatal(p.Pages, len(p.Clips), err)
	}
	n := p.Clips[0]
	if n.Kind != "nearmiss" || n.Slot != 2 || n.Cutoff != .7 || n.Score != .55 || n.Model != "second" {
		t.Fatal(n)
	}
	p, err = c.page(1)
	if err != nil || len(p.Clips) != 2 || p.Clips[0].Kind != "wake" || p.Clips[1].Kind != "mistake" || !p.Clips[1].At.Equal(at) {
		t.Fatal(p, err)
	}
	if _, err = c.page(-1); err == nil {
		t.Fatal("accepted negative page")
	}
	if _, err = c.page(2); err == nil {
		t.Fatal("accepted out of range page")
	}
	c.set(false)
	if p, err = c.page(0); err != nil || len(p.Clips) != 0 {
		t.Fatal(p, err)
	}
}
