package cli

import (
	"cmp"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/kumoSleeping/iridium/internal/api"
	cu "github.com/kumoSleeping/iridium/icu"
	"github.com/kumoSleeping/iridium/internal/passthrough"
	"github.com/kumoSleeping/iridium/internal/place"
)

func runICUWith(
	req passthrough.Request,
	callCU func(api.CURun) (api.CUResult, error),
) (passthrough.Result, error) {
	comp := normalizeICUComputer(req.Computer)
	script := strings.TrimSpace(req.Script)
	if script == "" {
		return passthrough.Result{}, errors.New("icu: script is empty")
	}

	rep, err := callCU(api.CURun{
		Computer: comp,
		Script:   script,
		Session:  strings.TrimSpace(req.Session),
		NoZones:  req.NoZones,
		Force:    req.Force,
	})
	if err != nil {
		target := comp
		if target == "" {
			target = "local"
		}
		return passthrough.Result{}, fmt.Errorf("icu on %s: %w", target, err)
	}
	if !rep.OK && rep.Text == "" && rep.MarkedBase64 == "" && rep.RawBase64 == "" {
		msg := strings.TrimSpace(rep.Error)
		if msg == "" {
			msg = "cu command failed"
		}
		return passthrough.Result{}, errors.New(msg)
	}

	text := strings.TrimSpace(rep.Text)
	if rep.Error != "" && !strings.Contains(text, rep.Error) {
		if text != "" {
			text += "\n"
		}
		text += "error: " + rep.Error
	}
	if text, err = withVideo(text, rep.VideoBase64); err != nil {
		return passthrough.Result{}, err
	}
	out := passthrough.Result{Text: text}
	imgB64 := cmp.Or(rep.MarkedBase64, rep.RawBase64)
	if imgB64 != "" && !req.NoImage {
		mime := cmp.Or(rep.MIME, "image/webp")
		if raw, err := base64.StdEncoding.DecodeString(imgB64); err == nil && len(raw) > 0 {
			if compressed, cmime, _, _, cerr := cu.CompressForTurn(raw, cu.DefaultMaxWidth, cu.DefaultQuality); cerr == nil {
				mime = cmime
				imgB64 = base64.StdEncoding.EncodeToString(compressed)
			}
		}
		out.MIME = mime
		out.Image = "data:" + mime + ";base64," + imgB64
	}
	return out, nil
}

// withVideo puts a recording in a file on this computer and says where after text.
func withVideo(text, video string) (string, error) {
	if video == "" {
		return text, nil
	}
	b, err := base64.StdEncoding.DecodeString(video)
	if err != nil {
		return "", fmt.Errorf("icu: decode the recording: %w", err)
	}
	path, err := cu.SaveRecording(b)
	if err != nil {
		return "", fmt.Errorf("icu: save the recording: %w", err)
	}
	return strings.TrimSpace(text + "\nvideo: " + path), nil
}

func normalizeICUComputer(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if machine, _, ok := place.Split(s); ok {
		return machine
	}
	return s
}
