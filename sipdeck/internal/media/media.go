// Package media validates uploaded audio and converts it to formats
// Asterisk plays natively (8 kHz and 16 kHz mono PCM WAV).
package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/gorick1/sipdeck/internal/store"
)

type Converter struct {
	FFmpeg    string
	SoundsDir string // converted files: <id>.wav, <id>.wav16
	TmpDir    string // where raw uploads are staged
}

// ErrUnsupported is returned for files that are not recognised audio.
var ErrUnsupported = &store.ValidationError{Msg: "unsupported file: upload MP3, WAV, OGG/Opus, FLAC, M4A/AAC or WebM audio"}

// sniff identifies the container from magic bytes and returns the ffmpeg
// demuxer to force. Forcing the demuxer means ffmpeg never guesses a
// format such as a playlist that could reference other files.
func sniff(h []byte) string {
	switch {
	case len(h) >= 12 && bytes.Equal(h[0:4], []byte("RIFF")) && bytes.Equal(h[8:12], []byte("WAVE")):
		return "wav"
	case len(h) >= 3 && bytes.Equal(h[0:3], []byte("ID3")):
		return "mp3"
	case len(h) >= 2 && h[0] == 0xFF && (h[1]&0xF6) == 0xF0: // ADTS AAC (layer bits 00)
		return "aac"
	case len(h) >= 2 && h[0] == 0xFF && (h[1]&0xE0) == 0xE0: // MPEG audio frame sync
		return "mp3"
	case len(h) >= 4 && bytes.Equal(h[0:4], []byte("OggS")):
		return "ogg"
	case len(h) >= 4 && bytes.Equal(h[0:4], []byte("fLaC")):
		return "flac"
	case len(h) >= 12 && bytes.Equal(h[4:8], []byte("ftyp")):
		return "mov" // m4a/mp4 audio
	case len(h) >= 4 && bytes.Equal(h[0:4], []byte{0x1A, 0x45, 0xDF, 0xA3}):
		return "matroska" // webm (browser recordings)
	}
	return ""
}

var allowedExt = map[string]bool{".mp3": true, ".wav": true, ".ogg": true, ".oga": true, ".opus": true, ".flac": true,
	".m4a": true, ".mp4": true, ".aac": true, ".webm": true, ".weba": true}

// CleanName reduces an uploaded file name to printable ASCII for display.
func CleanName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	out := strings.Map(func(r rune) rune {
		if r >= 0x20 && r < 0x7f && r != '"' && r != '<' && r != '>' {
			return r
		}
		return -1
	}, name)
	if len(out) > 80 {
		out = out[:80]
	}
	if out == "" || out == "." {
		out = "recording"
	}
	return out
}

// Import stages r (already size-limited by the caller), validates it and
// converts it. It returns the duration and bytes written.
func (c *Converter) Import(ctx context.Context, id, origName string, r io.Reader) (float64, int64, error) {
	if !store.ValidID(id) {
		return 0, 0, errors.New("bad id")
	}
	ext := strings.ToLower(filepath.Ext(origName))
	if ext != "" && !allowedExt[ext] {
		return 0, 0, ErrUnsupported
	}
	if err := os.MkdirAll(c.TmpDir, 0o700); err != nil {
		return 0, 0, err
	}
	if err := os.MkdirAll(c.SoundsDir, 0o750); err != nil {
		return 0, 0, err
	}
	tmp, err := os.CreateTemp(c.TmpDir, "upload-*")
	if err != nil {
		return 0, 0, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err := io.Copy(tmp, r); err != nil {
		return 0, 0, err
	}
	head := make([]byte, 16)
	n, _ := tmp.ReadAt(head, 0)
	format := sniff(head[:n])
	if format == "" {
		return 0, 0, ErrUnsupported
	}
	tmp.Close()

	out8 := filepath.Join(c.SoundsDir, id+".wav")
	out16 := filepath.Join(c.SoundsDir, id+".wav16")
	if err := c.convert(ctx, format, tmp.Name(), out8, 8000); err != nil {
		return 0, 0, err
	}
	if err := c.convert(ctx, format, tmp.Name(), out16, 16000); err != nil {
		os.Remove(out8)
		return 0, 0, err
	}
	fi, err := os.Stat(out8)
	if err != nil {
		return 0, 0, err
	}
	secs := float64(fi.Size()-44) / 16000.0 // 8 kHz * 16-bit mono
	if secs < 0.2 {
		c.Remove(id)
		return 0, 0, &store.ValidationError{Msg: "audio is empty or too short"}
	}
	return secs, fi.Size(), nil
}

func (c *Converter) convert(ctx context.Context, format, in, out string, rate int) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	tmpOut := out + ".part"
	// Argument vector only — no shell. -protocol_whitelist and a forced
	// demuxer stop ffmpeg from opening anything other than the staged file.
	cmd := exec.CommandContext(ctx, c.FFmpeg,
		"-nostdin", "-hide_banner", "-loglevel", "error", "-y",
		"-protocol_whitelist", "file",
		"-f", format, "-i", "file:"+in,
		"-map", "0:a:0", "-map_metadata", "-1", "-vn", "-sn", "-dn",
		"-t", "3600",
		"-ac", "1", "-ar", fmt.Sprint(rate), "-c:a", "pcm_s16le",
		"-f", "wav", "file:"+tmpOut)
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin"}
	var stderr bytes.Buffer
	cmd.Stderr = &limitWriter{w: &stderr, n: 4096}
	if err := cmd.Run(); err != nil {
		os.Remove(tmpOut)
		if ctx.Err() != nil {
			return &store.ValidationError{Msg: "audio conversion timed out"}
		}
		return &store.ValidationError{Msg: "could not decode audio file"}
	}
	if err := os.Chmod(tmpOut, 0o640); err != nil {
		return err
	}
	return os.Rename(tmpOut, out)
}

// Remove deletes the converted files for id.
func (c *Converter) Remove(id string) {
	if !store.ValidID(id) {
		return
	}
	os.Remove(filepath.Join(c.SoundsDir, id+".wav"))
	os.Remove(filepath.Join(c.SoundsDir, id+".wav16"))
}

// Path8k returns the 8 kHz WAV path for id (for streaming to the browser).
func (c *Converter) Path8k(id string) (string, error) {
	if !store.ValidID(id) {
		return "", errors.New("bad id")
	}
	return filepath.Join(c.SoundsDir, id+".wav"), nil
}

// SyncMOH makes SoundsDir/moh/<class>/ contain exactly the class's files.
// Files are symlinked (prefixed with their position so alpha order is
// the configured order) and anything else in the directory is removed.
func (c *Converter) SyncMOH(classes []store.MOHClass) error {
	root := filepath.Join(c.SoundsDir, "moh")
	if err := os.MkdirAll(root, 0o750); err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, cl := range classes {
		if !store.ValidID(cl.ID) {
			continue
		}
		keep[cl.ID] = true
		dir := filepath.Join(root, cl.ID)
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return err
		}
		want := map[string]string{}
		for i, mid := range cl.Media {
			if !store.ValidID(mid) {
				continue
			}
			for _, ext := range []string{".wav", ".wav16"} {
				want[fmt.Sprintf("%03d-%s%s", i, mid, ext)] = filepath.Join(c.SoundsDir, mid+ext)
			}
		}
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if _, ok := want[e.Name()]; !ok {
				os.Remove(filepath.Join(dir, e.Name()))
			}
		}
		for name, target := range want {
			p := filepath.Join(dir, name)
			if cur, err := os.Readlink(p); err == nil && cur == target {
				continue
			}
			os.Remove(p)
			if err := os.Symlink(target, p); err != nil {
				return err
			}
		}
	}
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if e.IsDir() && !keep[e.Name()] && store.ValidID(e.Name()) {
			os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
	return nil
}

type limitWriter struct {
	w io.Writer
	n int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if l.n <= 0 {
		return len(p), nil
	}
	if len(p) > l.n {
		l.w.Write(p[:l.n])
		l.n = 0
		return len(p), nil
	}
	l.n -= len(p)
	return l.w.Write(p)
}
