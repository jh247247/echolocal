package detect

import (
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/libcountertop/pkg/assistant/recordings"
	"github.com/ygelfand/libcountertop/pkg/inference/wake"
)

const clipTime = "20060102T150405.000Z"
const pageSize = 50

var clipName = regexp.MustCompile(`^(wake|nearmiss)-(\d{8}T\d{6}\.\d{3}Z)-s([12])-([A-Za-z0-9_.-]{1,96})-p([01]\.\d{4})-c(0\.\d{4})(-mistake)?\.wav$`)

type clipInfo struct {
	ID     string    `json:"id"`
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	Slot   int       `json:"slot"`
	Model  string    `json:"model"`
	Score  float64   `json:"score"`
	Cutoff float64   `json:"cutoff"`
}

type clipPage struct {
	Version int        `json:"version"`
	Page    int        `json:"page"`
	Pages   int        `json:"pages"`
	Clips   []clipInfo `json:"clips"`
}

func (d *Detect) Actions() []*esphome.Action {
	return []*esphome.Action{{
		Name: "wake_clips", Description: "List local wake scores, times and outcomes. No audio or transcripts.", Answers: true,
		Args: []esphome.Arg{{Name: "page", Type: esphome.ArgInt, Description: "Zero-based page, newest first.", Example: "0"}},
		Run:  func(call esphome.Call) (any, error) { return d.clips.page(call.Int("page")) },
	}, {
		Name: "wake_clip_audio", Description: "Read one page of a kept wake clip, not a voice request.", Answers: true,
		Args: []esphome.Arg{
			{Name: "id", Type: esphome.ArgString, Description: "Clip ID from wake_clips."},
			{Name: "page", Type: esphome.ArgInt, Description: "Zero-based WAV page.", Example: "0"},
		},
		Run: func(call esphome.Call) (any, error) { return d.clips.audio(call.String("id"), call.Int("page")) },
	}}
}

func (c *wakeClips) audio(id string, page int) (*recordings.Answer, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.keep.Get() {
		return nil, fmt.Errorf("wake clip storage is off")
	}
	files, err := os.ReadDir(c.dir)
	if err != nil {
		return nil, err
	}
	// The ID survives a late mistake label. Never use caller input as a path.
	var path string
	for _, f := range files {
		m := clipName.FindStringSubmatch(f.Name())
		if m != nil && f.Type().IsRegular() && m[2]+"-"+m[3] == id {
			if path != "" {
				return nil, fmt.Errorf("ambiguous wake clip")
			}
			path = filepath.Join(c.dir, f.Name())
		}
	}
	if path == "" {
		return nil, fmt.Errorf("unknown wake clip")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := int(info.Size())
	pages := (size + recordings.Page - 1) / recordings.Page
	if page < 0 || page >= pages {
		return nil, fmt.Errorf("invalid wake audio page")
	}
	offset := page * recordings.Page
	data := make([]byte, min(size-offset, recordings.Page))
	if _, err := f.ReadAt(data, int64(offset)); err != nil {
		return nil, err
	}
	return &recordings.Answer{Version: 1, ID: id, Page: page, Pages: pages, MIME: "audio/wav",
		Data: base64.StdEncoding.EncodeToString(data)}, nil
}

// Keep the wake prefix so silent wakes still share the same retention limit.
func (c *wakeClips) mistaken(d wake.Detection) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.keep.Get() {
		return
	}
	files, err := os.ReadDir(c.dir)
	if err != nil {
		slog.Error("finding silent wake", "err", err)
		return
	}
	prefix := fmt.Sprintf("wake-%s-s%d-", d.At.UTC().Format(clipTime), d.Slot+1)
	for _, f := range files {
		if strings.HasPrefix(f.Name(), prefix) && clipName.MatchString(f.Name()) && !strings.HasSuffix(f.Name(), "-mistake.wav") {
			path := filepath.Join(c.dir, f.Name())
			if err := os.Rename(path, strings.TrimSuffix(path, ".wav")+"-mistake.wav"); err != nil {
				slog.Error("labelling silent wake", "err", err)
			}
			return
		}
	}
}

func (c *wakeClips) page(page int) (clipPage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := clipPage{Version: 1, Page: page, Pages: 1, Clips: []clipInfo{}}
	if !c.keep.Get() {
		return out, nil
	}
	files, err := os.ReadDir(c.dir)
	if err != nil {
		return out, err
	}
	for _, f := range files {
		m := clipName.FindStringSubmatch(f.Name())
		if m == nil || !f.Type().IsRegular() {
			continue
		}
		at, err := time.Parse(clipTime, m[2])
		if err != nil {
			return out, err
		}
		score, err := strconv.ParseFloat(m[5], 64)
		if err != nil {
			return out, err
		}
		cutoff, err := strconv.ParseFloat(m[6], 64)
		if err != nil {
			return out, err
		}
		kind := m[1]
		if kind == "wake" && m[7] != "" {
			kind = "mistake"
		}
		out.Clips = append(out.Clips, clipInfo{ID: m[2] + "-" + m[3], At: at, Kind: kind,
			Slot: int(m[3][0] - '0'), Model: m[4], Score: score, Cutoff: cutoff})
	}
	slices.SortFunc(out.Clips, func(a, b clipInfo) int { return strings.Compare(b.ID, a.ID) })
	out.Pages = max(1, (len(out.Clips)+pageSize-1)/pageSize)
	if page < 0 || page >= out.Pages {
		return clipPage{}, fmt.Errorf("invalid wake clip page: %d", page)
	}
	start := page * pageSize
	out.Clips = out.Clips[start:min(len(out.Clips), start+pageSize)]
	return out, nil
}
