package cli

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	cu "github.com/kumoSleeping/iridium/icu"
	"github.com/kumoSleeping/iridium/internal/irhelp"
	"github.com/kumoSleeping/iridium/internal/passthrough"
)

func init() {
	localTools["see"] = func(args []string) int {
		if irhelp.Wants(args) {
			fmt.Fprint(os.Stdout, irhelp.Command("see"))
			return exitDone
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := runSeeCLI(ctx, args, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return exitError
		}
		return exitDone
	}
}

func runSeeTool(req passthrough.Request, load func(string) ([]byte, error)) (passthrough.Result, error) {
	if len(req.Paths) == 0 {
		return passthrough.Result{}, errors.New("see: paths must contain 1..8 image paths")
	}
	if len(req.Paths) > 8 {
		return passthrough.Result{}, errors.New("see: at most 8 images per call")
	}
	var cropRect *image.Rectangle
	if strings.TrimSpace(req.Crop) != "" {
		if len(req.Paths) != 1 {
			return passthrough.Result{}, errors.New("see: crop is only valid when paths has 1 image")
		}
		r, err := cu.ParseCrop(req.Crop)
		if err != nil {
			return passthrough.Result{}, fmt.Errorf("see: %w", err)
		}
		cropRect = &r
	}
	blocks := make([]passthrough.Block, 0, len(req.Paths)+1)
	notes := make([]string, 0, len(req.Paths))
	imgBlocks := make([]passthrough.Block, 0, len(req.Paths))
	for _, p := range req.Paths {
		raw, err := load(p)
		if err != nil {
			return passthrough.Result{}, fmt.Errorf("see %s: %w", p, err)
		}
		comp, mime, w, h, origW, origH, err := cu.CropAndCompressForTurn(raw, cropRect, cu.DefaultMaxWidth, 82)
		if err != nil {
			return passthrough.Result{}, fmt.Errorf("see %s: %w", p, err)
		}
		ext := strings.TrimPrefix(mime, "image/")
		if cropRect != nil {
			notes = append(notes, fmt.Sprintf("%s (crop %s from %dx%d -> %dx%d %s, %d KB)", p, strings.TrimSpace(req.Crop), origW, origH, w, h, ext, (len(comp)+1023)/1024))
		} else {
			notes = append(notes, fmt.Sprintf("%s (%dx%d %s, %d KB)", p, w, h, ext, (len(comp)+1023)/1024))
		}
		imgBlocks = append(imgBlocks, passthrough.Block{
			Type: "image",
			MIME: mime,
			Data: base64.StdEncoding.EncodeToString(comp),
		})
	}
	blocks = append(blocks, passthrough.TextBlock(strings.Join(notes, "\n")))
	blocks = append(blocks, imgBlocks...)
	return passthrough.Result{Content: blocks}, nil
}

func runSeeCLI(parent context.Context, args []string, out io.Writer) error {
	maxWidth := cu.DefaultMaxWidth
	quality := 82
	var cropStr, savePath string
	var paths []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			paths = append(paths, args[i+1:]...)
			i = len(args)
		case a == "--crop" && i+1 < len(args):
			i++
			cropStr = args[i]
		case strings.HasPrefix(a, "--crop="):
			cropStr = strings.TrimPrefix(a, "--crop=")
		case a == "--save" && i+1 < len(args):
			i++
			savePath = args[i]
		case strings.HasPrefix(a, "--save="):
			savePath = strings.TrimPrefix(a, "--save=")
		case a == "--max-width" && i+1 < len(args):
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 0 {
				return fmt.Errorf("ir see: invalid --max-width %q", args[i])
			}
			maxWidth = n
		case strings.HasPrefix(a, "--max-width="):
			n, err := strconv.Atoi(strings.TrimPrefix(a, "--max-width="))
			if err != nil || n < 0 {
				return fmt.Errorf("ir see: invalid %s", a)
			}
			maxWidth = n
		case a == "--quality" && i+1 < len(args):
			i++
			q, err := strconv.Atoi(args[i])
			if err != nil || q < 1 || q > 100 {
				return fmt.Errorf("ir see: invalid --quality %q (1..100)", args[i])
			}
			quality = q
		case strings.HasPrefix(a, "--quality="):
			q, err := strconv.Atoi(strings.TrimPrefix(a, "--quality="))
			if err != nil || q < 1 || q > 100 {
				return fmt.Errorf("ir see: invalid %s (1..100)", a)
			}
			quality = q
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("ir see: unknown flag %q (see: ir help see)", a)
		default:
			paths = append(paths, a)
		}
	}
	if len(paths) == 0 {
		return errors.New("ir see: expected at least one image path (local or /@ir/...)")
	}
	if len(paths) > 8 {
		return errors.New("ir see: at most 8 images per call")
	}
	var cropRect *image.Rectangle
	if strings.TrimSpace(cropStr) != "" {
		if len(paths) != 1 {
			return errors.New("ir see: --crop is only valid with a single image path")
		}
		r, err := cu.ParseCrop(cropStr)
		if err != nil {
			return fmt.Errorf("ir see: %w", err)
		}
		cropRect = &r
	}
	if savePath != "" && len(paths) != 1 {
		return errors.New("ir see: --save is only valid with a single image path")
	}
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	e := newToolEnv(ctx)
	return runSeeCLIWith(paths, cropRect, maxWidth, quality, savePath, e.loadImage, out)
}

func runSeeCLIWith(
	paths []string,
	cropRect *image.Rectangle,
	maxWidth, quality int,
	savePath string,
	load func(string) ([]byte, error),
	out io.Writer,
) error {
	for _, p := range paths {
		raw, err := load(p)
		if err != nil {
			return fmt.Errorf("ir see %s: %w", p, err)
		}
		comp, mime, w, h, origW, origH, err := cu.CropAndCompressForTurn(raw, cropRect, maxWidth, quality)
		if err != nil {
			return fmt.Errorf("ir see %s: %w", p, err)
		}
		ext := strings.TrimPrefix(mime, "image/")
		if savePath != "" {
			if err := os.MkdirAll(filepath.Dir(savePath), 0755); err != nil {
				return fmt.Errorf("ir see: save %s: %w", savePath, err)
			}
			if err := os.WriteFile(savePath, comp, 0644); err != nil {
				return fmt.Errorf("ir see: save %s: %w", savePath, err)
			}
			fmt.Fprintf(out, "saved %s -> %s (%dx%d -> %dx%d %s, %d KB)\n", p, savePath, origW, origH, w, h, ext, (len(comp)+1023)/1024)
		} else {
			fmt.Fprintf(out, "%s (%dx%d -> %dx%d %s, %d KB)\n", p, origW, origH, w, h, ext, (len(comp)+1023)/1024)
		}
	}
	return nil
}

func readLocalImage(p string) ([]byte, error) {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			p = filepath.Join(home, p[2:])
		}
	}
	return os.ReadFile(p)
}
