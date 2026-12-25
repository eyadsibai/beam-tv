package message

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// Movie uses only fixed names in a private session directory. A short, silent
// clip gives the receiver time to start, then it holds the first frame. The picture is read and
// converted once, and that frame repeated: doing it for every frame took about three times the computing.
func Movie(ctx context.Context, dir string, opts Options) (string, error) {
	frame := filepath.Join(dir, "picture.png")
	if err := Save(ctx, opts, frame); err != nil {
		return "", err
	}
	defer os.Remove(frame)
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	ffmpeg, err := FFmpeg(ctx)
	if err != nil {
		return "", errors.New("the message video needs FFmpeg")
	}
	cmd := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-v", "error", "-threads", "1", "-filter_threads", "1", "-framerate", "2", "-i", "picture.png", "-vf", "format=yuv420p,loop=loop=-1:size=1", "-t", "60", "-an", "-c:v", "libx264", "-preset", "ultrafast", "-tune", "stillimage", "-pix_fmt", "yuv420p", "-threads", "2", "-movflags", "+faststart", "message.mp4")
	cmd.Dir = dir
	cmd.Env = withoutReport()
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("couldn't make the message video with FFmpeg; check that libx264 is installed")
	}
	return filepath.Join(dir, "message.mp4"), nil
}
