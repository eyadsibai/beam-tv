package caster

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

const documentBytes = 200 << 20

// What LibreOffice turns into pages here.
var slideFiles = []string{".pptx", ".ppt", ".ppsx", ".pps", ".odp"}

// pages are what a presentation shows: how many there are, and the picture of one of them. A
// document's are drawn when they're needed, into the presentation's private folder: a long one starts at once.
type pages struct {
	count int
	drawn bool // by draw, and of no use once the page is made
	draw  func(ctx context.Context, i int) (string, error)
}

// presentationPages reads the photos or the document at path, before anything is asked of the TV.
func presentationPages(ctx context.Context, path, scratch string, out io.Writer) (pages, error) {
	path = py.ExpandUser(path)
	info, err := os.Stat(path)
	if err != nil {
		return pages{}, errors.New("can't open that folder or file")
	}
	ext := strings.ToLower(filepath.Ext(path))
	switch {
	case info.IsDir():
		fmt.Fprintln(out, "Checking the photos…") // a large album takes a while
		photos, err := photoAlbum(ctx, path, scratch)
		if err != nil {
			return pages{}, err
		}
		return pages{len(photos), false, func(_ context.Context, i int) (string, error) { return photos[i], nil }}, nil
	case !info.Mode().IsRegular() || ext != ".pdf" && !slices.Contains(slideFiles, ext):
		return pages{}, errors.New("present shows a folder of photos, a PDF or slides (" + strings.Join(slideFiles, ", ") + ")")
	}
	copied := filepath.Join(scratch, "document"+ext) // the copy: saving the original again changes nothing here
	if err := copyDocument(path, copied); err != nil {
		return pages{}, err
	}
	if ext != ".pdf" {
		fmt.Fprintln(out, "Reading the slides…")
		if copied, err = slidesToPDF(ctx, copied, scratch); err != nil {
			return pages{}, err
		}
	}
	return pdfPages(ctx, copied, scratch)
}

func copyDocument(from, to string) error {
	unread := errors.New("couldn't read that file")
	in, err := os.OpenFile(from, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return unread
	}
	defer in.Close()
	if info, err := in.Stat(); err != nil || !info.Mode().IsRegular() {
		return unread
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return errors.New("couldn't keep a private copy of the document")
	}
	n, err := io.Copy(out, io.LimitReader(in, documentBytes+1))
	if err := errors.Join(err, out.Close()); err != nil {
		return errors.New("couldn't keep a private copy of the document")
	}
	if n > documentBytes {
		return errors.New("that document is over the 200 MiB limit")
	}
	return nil
}

func pdfPages(ctx context.Context, path, scratch string) (pages, error) {
	said, err := documentTool(ctx, time.Minute, "pdfinfo", path)
	switch {
	case ctx.Err() != nil:
		return pages{}, ctx.Err()
	case errors.Is(err, exec.ErrNotFound):
		return pages{}, errors.New("showing a PDF needs pdfinfo and pdftoppm: install poppler (poppler-utils on Debian, Ubuntu and Fedora)")
	case err != nil && strings.Contains(strings.ToLower(said), "password"):
		return pages{}, errors.New("that PDF needs a password, so its pages can't be drawn")
	case err != nil:
		return pages{}, errors.New("can't read that PDF")
	}
	count := 0
	for line := range strings.Lines(said) {
		if n, ok := strings.CutPrefix(line, "Pages:"); ok {
			count, _ = strconv.Atoi(strings.TrimSpace(n))
		}
	}
	if count < 1 {
		return pages{}, errors.New("that document has no pages")
	}
	return pages{count, true, func(ctx context.Context, i int) (string, error) {
		n := strconv.Itoa(i + 1)
		drawn := filepath.Join(scratch, "drawn-"+n)
		_, err := documentTool(ctx, time.Minute, "pdftoppm", "-f", n, "-l", n, "-singlefile", "-scale-to", "1920", "-png", path, drawn)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if errors.Is(err, exec.ErrNotFound) {
			return "", errors.New("showing a PDF needs pdftoppm: install poppler (poppler-utils on Debian, Ubuntu and Fedora)")
		}
		if err != nil {
			return "", fmt.Errorf("couldn't draw page %s of the document", n)
		}
		return drawn + ".png", nil
	}}, nil
}

// slidesProfile is what LibreOffice runs with: no macros, and nothing fetched that a document links to. It
// has a profile of its own, so it also works beside a LibreOffice that is open.
const slidesProfile = `<?xml version="1.0" encoding="UTF-8"?>
<oor:items xmlns:oor="http://openoffice.org/2001/registry" xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
<item oor:path="/org.openoffice.Office.Common/Security/Scripting"><prop oor:name="DisableMacrosExecution" oor:op="fuse"><value>true</value></prop></item>
<item oor:path="/org.openoffice.Office.Common/Security/Scripting"><prop oor:name="BlockUntrustedRefererLinks" oor:op="fuse"><value>true</value></prop></item>
<item oor:path="/org.openoffice.Office.Common/Security/Scripting"><prop oor:name="DisableActiveContent" oor:op="fuse"><value>true</value></prop></item>
</oor:items>
`

func slidesToPDF(ctx context.Context, path, scratch string) (string, error) {
	profile := filepath.Join(scratch, "libreoffice")
	made := filepath.Join(scratch, "slides")
	if err := errors.Join(os.MkdirAll(filepath.Join(profile, "user"), 0o700), os.Mkdir(made, 0o700),
		os.WriteFile(filepath.Join(profile, "user", "registrymodifications.xcu"), []byte(slidesProfile), 0o600)); err != nil {
		return "", errors.New("couldn't make a private folder for the slides")
	}
	office := "soffice"
	if _, err := exec.LookPath(office); err != nil {
		office = "libreoffice"
		if runtime.GOOS == "darwin" { // the app from its website puts nothing on the PATH
			office = "/Applications/LibreOffice.app/Contents/MacOS/soffice"
		}
	}
	_, err := documentTool(ctx, 3*time.Minute, office, "-env:UserInstallation="+(&url.URL{Scheme: "file", Path: profile}).String(),
		"--headless", "--norestore", "--convert-to", "pdf", "--outdir", made, path)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return "", errors.New("showing slides needs LibreOffice: install LibreOffice, or save them as a PDF")
	}
	pdf := filepath.Join(made, "document.pdf")
	// LibreOffice also ends well after a file it couldn't load.
	if info, statErr := os.Stat(pdf); err != nil || statErr != nil || info.Size() == 0 {
		return "", errors.New("LibreOffice couldn't read those slides: try saving them as a PDF")
	}
	return pdf, nil
}

// documentTool runs one of the programs that read documents, and gives what it said. It runs in a process
// group of its own that ends with it, as LibreOffice's command is a script that starts another.
func documentTool(ctx context.Context, limit time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &said, &said
	cmd.Env = append(os.Environ(), "LC_ALL=C.UTF-8")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	return said.String(), err
}

// clip is page i as the short silent video a TV is sent.
func (p pages) clip(ctx context.Context, scratch string, i int) (string, error) {
	picture, err := p.draw(ctx, i)
	if err != nil {
		return "", err
	}
	if p.drawn {
		defer os.Remove(picture)
	}
	return photoClip(ctx, scratch, picture)
}
