package message

import (
	"context"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
)

// Save makes one private local PNG. An existing file or link is never replaced.
// The final name is linked only after the complete picture has been written.
func Save(ctx context.Context, opts Options, path string) error {
	if !strings.EqualFold(filepath.Ext(path), ".png") {
		return errors.New("the picture's filename must end in .png")
	}
	if _, err := os.Lstat(path); err == nil {
		return errors.New("the picture already exists; choose another filename")
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New("could not check the output filename")
	}
	p, err := Render(ctx, opts)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".rimokon-message-*.png")
	if err != nil {
		return errors.New("could not create the picture in that folder")
	}
	defer os.Remove(f.Name())
	err = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(f, p.Image)
	err = errors.Join(err, f.Close())
	if err != nil {
		return errors.New("could not write the picture")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Link(f.Name(), path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errors.New("the picture already exists; choose another filename")
		}
		return errors.New("could not save the picture in that folder")
	}
	return nil
}
