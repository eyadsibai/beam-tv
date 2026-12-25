package caster

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

const (
	photoLimit  = 100
	photoBytes  = 40 << 20
	albumBytes  = 400 << 20
	photoPixels = 64_000_000 // a phone's 50 megapixels fit
	photoSide   = 8192
	clipBytes   = 16 << 20
)

// photoAlbum takes a bounded snapshot of the chosen folder before contacting
// the TV. A changed or linked directory entry cannot substitute another file.
func photoAlbum(ctx context.Context, folder, scratch string) ([]string, error) {
	root, err := os.OpenRoot(py.ExpandUser(folder))
	if err != nil {
		return nil, errors.New("can't open the local photo folder")
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return nil, errors.New("can't open the local photo folder")
	}
	defer dir.Close()
	type photo struct {
		name string
		info os.FileInfo
	}
	var photos []photo
	var recordedBytes int64
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entries, err := dir.ReadDir(256)
		for _, entry := range entries {
			name := entry.Name()
			ext := strings.ToLower(filepath.Ext(name))
			if strings.HasPrefix(name, ".") || ext != ".png" && ext != ".jpeg" && ext != ".jpg" {
				continue
			}
			info, statErr := entry.Info()
			if statErr != nil {
				return nil, errors.New("couldn't inspect an image in the photo folder")
			}
			if !info.Mode().IsRegular() {
				continue
			}
			if len(photos) >= photoLimit {
				return nil, fmt.Errorf("a presentation can contain at most %d photos", photoLimit)
			}
			if info.Size() > photoBytes {
				return nil, errors.New("a photo exceeds the 40 MiB size limit")
			}
			recordedBytes += info.Size()
			if recordedBytes > albumBytes {
				return nil, errors.New("the photos exceed the 400 MiB album limit")
			}
			photos = append(photos, photo{name, info})
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errors.New("couldn't read the photo folder")
		}
	}
	if len(photos) == 0 {
		return nil, errors.New("the folder contains no regular PNG or JPEG photos")
	}
	sort.SliceStable(photos, func(i, j int) bool { return photoOrderLess(photos[i].name, photos[j].name) })
	var pages []string
	var total int
	for i, photo := range photos {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file, err := root.OpenFile(photo.name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, errors.New("a photo changed while reading the folder")
		}
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, photo.info) {
			file.Close()
			return nil, errors.New("a photo changed while reading the folder")
		}
		if info.Size() > photoBytes {
			file.Close()
			return nil, errors.New("a photo exceeds the 40 MiB size limit")
		}
		data, err := io.ReadAll(io.LimitReader(file, photoBytes+1))
		closeErr := file.Close()
		if err != nil || closeErr != nil {
			return nil, errors.New("couldn't read a photo")
		}
		if len(data) > photoBytes {
			return nil, errors.New("a photo exceeds the 40 MiB size limit")
		}
		total += len(data)
		if total > albumBytes {
			return nil, errors.New("the photos exceed the 400 MiB album limit")
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || format != "jpeg" && format != "png" {
			return nil, errors.New("the photo folder contains an invalid PNG or JPEG")
		}
		ext := strings.ToLower(filepath.Ext(photo.name))
		if (format == "png") != (ext == ".png") {
			return nil, errors.New("a photo's format does not match its file extension")
		}
		if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > photoSide || cfg.Height > photoSide || cfg.Width > photoPixels/cfg.Height {
			return nil, errors.New("a photo exceeds the 64 megapixel or 8192 pixel side limit")
		}
		// Decode the bounded local bytes before any receiver is touched.
		if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
			return nil, errors.New("the photo folder contains an invalid PNG or JPEG")
		}
		path := filepath.Join(scratch, fmt.Sprintf("photo-%03d.%s", i, format))
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return nil, errors.New("couldn't keep a private photo copy")
		}
		pages = append(pages, path)
	}
	return pages, nil
}

func photoOrderLess(a, b string) bool {
	if naturalLess(a, b) {
		return true
	}
	if naturalLess(b, a) {
		return false
	}
	return a < b
}

// photoClip creates one bounded, finite, silent video clip. No original photo
// or metadata is served by the HTTP server. Its first frame is held by pause.
func photoClip(ctx context.Context, scratch, path string) (string, error) {
	file, err := os.CreateTemp(scratch, "page-*.mp4")
	if err != nil {
		return "", errors.New("couldn't create a private presentation page")
	}
	out := file.Name()
	if err := file.Close(); err != nil {
		os.Remove(out)
		return "", errors.New("couldn't create a private presentation page")
	}
	keep := false
	defer func() {
		if !keep {
			os.Remove(out)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	// The only input is the validated, bounded local snapshot. Keep the image's
	// aspect ratio, letterbox it, discard metadata, and strip all other streams.
	cmd := exec.CommandContext(ctx, "ffmpeg", "-y", "-v", "error", "-nostdin", "-protocol_whitelist", "file",
		"-filter_threads", "1", "-f", "image2", "-pattern_type", "none", "-loop", "1", "-framerate", "5", "-i", path,
		"-t", "60", "-map", "0:v:0", "-an", "-sn", "-dn", "-map_metadata", "-1",
		"-vf", "scale=1920:1080:force_original_aspect_ratio=decrease:force_divisible_by=2:in_range=auto:out_range=tv,pad=1920:1080:(ow-iw)/2:(oh-ih)/2:black,setsar=1",
		"-c:v", "libx264", "-preset", "ultrafast", "-color_range", "tv", "-pix_fmt", "yuv420p", "-threads", "1", "-movflags", "+faststart", "-fs", fmt.Sprint(clipBytes), out)
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("couldn't render a presentation page with FFmpeg. Check that ffmpeg and libx264 are installed")
	}
	info, err := os.Stat(out)
	if err != nil || info.Size() == 0 || info.Size() >= clipBytes {
		return "", errors.New("the rendered presentation page is empty or exceeds its size limit")
	}
	// A size-limited or broken encoder may exit successfully with a partial
	// clip. Check the actual finite video before replacing receiver media.
	probe, err := Probe(ctx, out)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil || !strings.HasPrefix(probe.Format, "mov,mp4") || !(probe.Duration >= 59 && probe.Duration <= 61) || len(probe.Streams) != 1 {
		return "", errors.New("the rendered presentation page is not a complete MP4 clip")
	}
	stream := probe.Streams[0]
	if stream.Type != "video" || stream.Codec != "h264" || stream.PixFmt != "yuv420p" || stream.Width != 1920 || stream.Height != 1080 {
		return "", errors.New("the rendered presentation page is not a compatible H.264 clip")
	}
	keep = true
	return out, nil
}
