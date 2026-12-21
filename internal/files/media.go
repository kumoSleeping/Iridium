package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
)

const (
	// Thresholds below which already browser-playable media is served as-is.
	videoTranscodeMin = 512 << 10 // 512 KB
	audioTranscodeMin = 128 << 10 // 128 KB

	// Keep the original when transcoding a browser-playable file saves less than 10%.
	mediaKeepNum = 9
	mediaKeepDen = 10

	mediaProfileV = "v1"
	mediaProfileA = "a1"

	videoTranscodeTimeout = 90 * time.Second
	audioTranscodeTimeout = 30 * time.Second
	videoThumbTimeout     = 15 * time.Second
)

type mediaJob struct {
	done chan struct{}
	path string
	typ  string
	ok   bool
	err  error
}

var (
	ffmpegOnce sync.Once
	ffmpegExec string
	lookFFmpeg = exec.LookPath
)

func ffmpegPath() string {
	ffmpegOnce.Do(func() {
		p, err := lookFFmpeg("ffmpeg")
		if err == nil {
			ffmpegExec = p
		}
	})
	return ffmpegExec
}

func hasFFmpeg() bool { return ffmpegPath() != "" }

// MediaPreview reports whether r asks for a strongly compressed, browser-playable media preview.
// Downloads (?download) always receive original bytes.
func MediaPreview(r *http.Request) bool {
	q := r.URL.Query()
	return q.Get("preview") == "media" && !q.Has("download")
}

func browserPlayableVideo(typ string) bool {
	switch baseType(typ) {
	case "video/mp4", "video/webm", "video/ogg":
		return true
	}
	return false
}

func browserPlayableAudio(typ string) bool {
	switch baseType(typ) {
	case "audio/mpeg", "audio/mp4", "audio/ogg", "audio/webm":
		return true
	}
	return false
}

// ServeMediaPreview serves a strongly compressed preview copy of a video or audio file when
// ffmpeg is available (cached in thumbsDir, with Range + faststart), falling back to the
// original file when ffmpeg is absent, the file is already tiny, or transcoding fails.
func (s *Service) ServeMediaPreview(w http.ResponseWriter, r *http.Request, path string) {
	if st, err := os.Stat(path); err == nil {
		v := r.URL.Query().Get("v")
		ms := strconv.FormatInt(st.ModTime().UnixMilli(), 10)
		if v == ms || v == fmt.Sprintf("%d-%d", st.ModTime().UnixMilli(), st.Size()) {
			r = r.WithContext(context.WithValue(r.Context(), keptKey{}, true))
		}
	}
	if out, typ, ok := s.mediaPreviewFile(r.Context(), path); ok {
		s.serve(w, r, out, typ, false)
		return
	}
	s.serve(w, r, path, sniff(path), false)
}

func (s *Service) mediaPreviewFile(ctx context.Context, path string) (string, string, bool) {
	if !hasFFmpeg() {
		return "", "", false
	}
	typ := sniff(path)
	k := kind(typ)
	if k != api.FileKindVideo && k != api.FileKindAudio {
		return "", "", false
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return "", "", false
	}
	native := (k == api.FileKindVideo && browserPlayableVideo(typ)) || (k == api.FileKindAudio && browserPlayableAudio(typ))
	if k == api.FileKindVideo && native && st.Size() <= videoTranscodeMin {
		return "", "", false
	}
	if k == api.FileKindAudio && native && st.Size() <= audioTranscodeMin {
		return "", "", false
	}
	dir := s.thumbsDir()
	if dir == "" {
		return "", "", false
	}
	profile, ext, outTyp := mediaProfileA, ".m4a", "audio/mp4"
	if k == api.FileKindVideo {
		profile, ext, outTyp = mediaProfileV, ".mp4", "video/mp4"
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("media\x00%s\x00%d\x00%d\x00%s", path, st.Size(), st.ModTime().UnixNano(), profile)))
	key := "media-" + hex.EncodeToString(sum[:16])
	target := filepath.Join(dir, key+ext)
	origMark := filepath.Join(dir, key+".orig")

	if fi, err := os.Lstat(target); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
		return target, outTyp, true
	}
	if native {
		if _, err := os.Lstat(origMark); err == nil {
			return "", "", false
		}
	}

	job, leader := s.joinMediaJob(key)
	if leader {
		go func() {
			defer s.finishMediaJob(key, job)
			out, otyp, ok, err := s.runMediaTranscode(path, st.Size(), dir, target, origMark, ext, outTyp, k, native)
			job.path, job.typ, job.ok, job.err = out, otyp, ok, err
		}()
	}

	select {
	case <-job.done:
		return job.path, job.typ, job.ok
	case <-ctx.Done():
		return "", "", false
	}
}

func (s *Service) joinMediaJob(key string) (*mediaJob, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mediaJobs == nil {
		s.mediaJobs = map[string]*mediaJob{}
	}
	if j, ok := s.mediaJobs[key]; ok {
		return j, false
	}
	j := &mediaJob{done: make(chan struct{})}
	s.mediaJobs[key] = j
	return j, true
}

func (s *Service) finishMediaJob(key string, j *mediaJob) {
	close(j.done)
	s.mu.Lock()
	if s.mediaJobs[key] == j {
		delete(s.mediaJobs, key)
	}
	s.mu.Unlock()
}

func (s *Service) runMediaTranscode(path string, origSize int64, dir, target, origMark, ext, outTyp string, k api.FileKind, native bool) (string, string, bool, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", false, err
	}
	tmp, err := os.CreateTemp(dir, ".media-*"+ext)
	if err != nil {
		return "", "", false, err
	}
	tmpName := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpName)

	timeout := audioTranscodeTimeout
	var args []string
	if k == api.FileKindVideo {
		timeout = videoTranscodeTimeout
		args = []string{
			"-nostdin", "-y", "-loglevel", "error", "-threads", "2",
			"-i", path,
			"-map", "0:v:0", "-map", "0:a:0?",
			"-vf", "scale='min(1280,iw)':'min(720,ih)':force_original_aspect_ratio=decrease:force_divisible_by=2",
			"-c:v", "libx264", "-preset", "veryfast", "-crf", "30",
			"-maxrate", "1200k", "-bufsize", "2400k", "-pix_fmt", "yuv420p",
			"-c:a", "aac", "-b:a", "64k", "-ac", "2",
			"-movflags", "+faststart",
			tmpName,
		}
	} else {
		args = []string{
			"-nostdin", "-y", "-loglevel", "error", "-threads", "2",
			"-i", path,
			"-vn", "-map", "0:a:0",
			"-c:a", "aac", "-b:a", "64k", "-ac", "2",
			"-movflags", "+faststart",
			tmpName,
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpegPath(), args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		if s.o.Logf != nil {
			s.o.Logf("files: media preview transcode %s failed: %v (%s)", filepath.Base(path), err, strings.TrimSpace(string(out)))
		}
		return "", "", false, err
	}
	fi, err := os.Stat(tmpName)
	if err != nil || fi.Size() == 0 {
		return "", "", false, errors.New("empty transcode output")
	}
	if native && fi.Size()*mediaKeepDen >= origSize*mediaKeepNum {
		_ = os.WriteFile(origMark, nil, 0o600)
		return "", "", false, nil
	}
	if err := os.Rename(tmpName, target); err != nil {
		return "", "", false, err
	}
	return target, outTyp, true, nil
}

// videoThumbFile extracts a JPEG poster frame from a video file using ffmpeg, cached in thumbsDir.
func (s *Service) videoThumbFile(ctx context.Context, path string, side int) (string, error) {
	if !hasFFmpeg() {
		return "", ErrNotImage
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return "", ErrNotImage
	}
	dir := s.thumbsDir()
	if dir == "" {
		return "", errors.New("invalid thumbnail cache directory")
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("vthumb\x00%s\x00%d\x00%d\x00%d", path, st.Size(), st.ModTime().UnixNano(), side)))
	key := "vthumb-" + hex.EncodeToString(sum[:16])
	target := filepath.Join(dir, key+".jpg")
	if fi, err := os.Lstat(target); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
		return target, nil
	}

	job, leader := s.joinMediaJob(key)
	if leader {
		go func() {
			defer s.finishMediaJob(key, job)
			out, err := s.runVideoThumb(path, dir, target, side)
			job.path, job.ok, job.err = out, err == nil, err
		}()
	}

	select {
	case <-job.done:
		if job.err != nil || !job.ok {
			if job.err != nil {
				return "", job.err
			}
			return "", ErrNotImage
		}
		return job.path, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (s *Service) runVideoThumb(path, dir, target string, side int) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	scale := fmt.Sprintf("scale='min(%d,iw)':'min(%d,ih)':force_original_aspect_ratio=decrease", side, side)
	// Try 0.5s first to skip black intro frames; fall back to 0s for very short clips.
	for _, seek := range []string{"0.5", "0"} {
		tmp, err := os.CreateTemp(dir, ".vthumb-*.jpg")
		if err != nil {
			return "", err
		}
		tmpName := tmp.Name()
		_ = tmp.Close()

		ctx, cancel := context.WithTimeout(context.Background(), videoThumbTimeout)
		cmd := exec.CommandContext(ctx, ffmpegPath(),
			"-nostdin", "-y", "-loglevel", "error",
			"-ss", seek, "-i", path,
			"-frames:v", "1", "-vf", scale, "-q:v", "4",
			tmpName,
		)
		err = cmd.Run()
		cancel()
		if err == nil {
			if fi, serr := os.Stat(tmpName); serr == nil && fi.Size() > 0 {
				if rerr := os.Rename(tmpName, target); rerr != nil {
					_ = os.Remove(tmpName)
					return "", rerr
				}
				return target, nil
			}
		}
		_ = os.Remove(tmpName)
	}
	return "", ErrNotImage
}
