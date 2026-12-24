package detect

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/libcountertop/pkg/audio/capture"
	"github.com/ygelfand/libcountertop/pkg/inference/wake"
	"github.com/ygelfand/libcountertop/pkg/runtime/safe"

	"github.com/ygelfand/echolocal/internal/component"
	"github.com/ygelfand/echolocal/internal/feature/mute"
	"github.com/ygelfand/echolocal/internal/feature/wakeword"
	"github.com/ygelfand/echolocal/internal/hardware/mic"
)

const clipsPerKind = 100

var clipModel = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,96}$`)

type wakeClips struct {
	dir           string
	source        *mic.Source
	keep          *esphome.Switch
	wakes, misses *esphome.Sensor
	mu            sync.Mutex
	since         atomic.Int64
}

func newWakeClips(dir string, src *mic.Source) *wakeClips {
	count := func(id, label string) *esphome.Sensor {
		return &esphome.Sensor{Base: esphome.Base{ObjectID: id, Name: label,
			DeviceID: component.DeviceMicrophone, Category: esphome.CategoryDiagnostic}}
	}
	c := &wakeClips{dir: dir, source: src,
		keep: &esphome.Switch{Base: esphome.Base{ObjectID: "keep_wake_clips", Name: "Keep wake clips",
			DeviceID: component.DeviceMicrophone, Category: esphome.CategoryConfig}},
		wakes: count("wake_clips", "Wake clips"), misses: count("near_miss_clips", "Near miss clips")}
	c.keep.OnCommand = c.set
	c.since.Store(src.Mark())
	c.count(nil)
	c.keep.Set(false)
	if err := os.RemoveAll(dir + ".deleting"); err != nil {
		slog.Error("finishing wake clip deletion", "err", err)
	}
	if files, err := os.ReadDir(dir); err == nil {
		c.count(files)
		c.keep.Set(true)
	} else if !errors.Is(err, os.ErrNotExist) {
		slog.Error("reading wake clips", "err", err)
	}
	return c
}

func (c *wakeClips) set(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if on == c.keep.Get() {
		return
	}
	if on {
		if err := os.Mkdir(c.dir, 0o700); err != nil {
			slog.Error("enabling wake clips", "err", err)
			return
		}
		c.since.Store(c.source.Mark())
		c.keep.Set(true)
		return
	}
	trash := c.dir + ".deleting"
	if err := os.Rename(c.dir, trash); err != nil {
		slog.Error("disabling wake clips", "err", err)
		return
	}
	c.keep.Set(false)
	c.count(nil)
	if err := os.RemoveAll(trash); err != nil {
		slog.Error("deleting wake clips", "err", err)
	}
}

func (c *wakeClips) candidate(d wake.Detection, model string, at time.Time) {
	if !c.keep.Get() {
		return
	}
	if d.Slot >= wakeword.Slots {
		c.since.Store(c.source.Mark())
		return
	}
	if !clipModel.MatchString(model) {
		return
	}
	since := c.since.Load()
	pcm, err := c.source.WakeWindow(at, 4*time.Second, since)
	if errors.Is(err, capture.ErrGone) {
		return
	}
	if err != nil {
		slog.Error("capturing wake clip", "err", err)
		return
	}
	kind := "wake"
	if d.Score < d.Cutoff {
		kind = "nearmiss"
	}
	name := fmt.Sprintf("%s-%s-s%d-%s-p%.4f-c%.4f.wav", kind,
		at.UTC().Format("20060102T150405.000Z"), d.Slot+1, model, d.Score, d.Cutoff)
	safe.Go("wake clip", func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if !c.keep.Get() || since != c.since.Load() {
			return
		}
		if err := c.save(kind, name, pcm); err != nil {
			slog.Error("saving wake clip", "err", err)
		}
	})
}

func (c *wakeClips) save(kind, name string, pcm []int16) error {
	files, err := os.ReadDir(c.dir)
	if err != nil {
		return err
	}
	var old []string
	for _, f := range files {
		if strings.HasPrefix(f.Name(), kind+"-") && strings.HasSuffix(f.Name(), ".wav") {
			old = append(old, f.Name())
		}
	}
	tmp := filepath.Join(c.dir, ".writing")
	if err := capture.Write(tmp, pcm, mic.Rate, 1); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	for len(old) >= clipsPerKind {
		if err := os.Remove(filepath.Join(c.dir, old[0])); err != nil {
			return err
		}
		old = old[1:]
	}
	if err := os.Rename(tmp, filepath.Join(c.dir, name)); err != nil {
		return err
	}
	files, err = os.ReadDir(c.dir)
	if err != nil {
		return err
	}
	c.count(files)
	return nil
}

func (c *wakeClips) count(files []os.DirEntry) {
	var wakes, misses float32
	for _, f := range files {
		if strings.HasPrefix(f.Name(), "wake-") {
			wakes++
		} else if strings.HasPrefix(f.Name(), "nearmiss-") {
			misses++
		}
	}
	c.wakes.Set(wakes)
	c.misses.Set(misses)
}

func (c *wakeClips) observe(d wake.Detection, model string, at time.Time) {
	if !c.keep.Get() {
		return
	}
	muted, err := mute.Get().Muted()
	if err != nil || muted {
		c.since.Store(c.source.Mark())
		return
	}
	c.candidate(d, model, at)
}
