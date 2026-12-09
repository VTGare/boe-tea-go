package spool

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/disgoorg/disgo/discord"
)

var ErrTooLarge = errors.New("spooled file exceeds max size")

// Config limits how many media payloads are in flight and where they're
// spooled on disk. Files are deleted right after sending, so nothing
// piles up. Zero values mean defaults.
type Config struct {
	// MaxConcurrent caps how many payloads are in flight at once.
	MaxConcurrent int

	Dir string
}

// DefaultMaxConcurrent is the default Config.MaxConcurrent.
const DefaultMaxConcurrent = 5

const filePrefix = "bt-"

// DefaultDir returns the built-in spool directory.
func DefaultDir() string {
	return filepath.Join(os.TempDir(), "boe-tea-spool")
}

// DefaultConfig returns the built-in config.
func DefaultConfig() Config {
	return Config{
		MaxConcurrent: DefaultMaxConcurrent,
		Dir:           DefaultDir(),
	}
}

var (
	mu    sync.RWMutex
	slots = make(chan struct{}, DefaultMaxConcurrent)
	dir   = DefaultDir()
)

func currentDir() string {
	mu.RLock()
	d := dir
	mu.RUnlock()

	return d
}

// Configure applies the config, using defaults for zero values, creates
// the directory and deletes files left over from earlier runs. Call it
// once at startup. It returns the config actually in use.
func Configure(c Config) Config {
	defaults := DefaultConfig()

	if c.MaxConcurrent > 0 {
		defaults.MaxConcurrent = c.MaxConcurrent
	}

	if c.Dir != "" {
		defaults.Dir = filepath.Clean(c.Dir)
	}

	mu.Lock()
	slots = make(chan struct{}, defaults.MaxConcurrent)
	dir = defaults.Dir
	mu.Unlock()

	_ = os.MkdirAll(defaults.Dir, 0o700)
	Sweep()

	return defaults
}

// Acquire waits for a free payload slot and returns a release function
// bound to the slot channel that was acquired.
func Acquire(ctx context.Context) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}

	mu.RLock()
	ch := slots
	mu.RUnlock()

	select {
	case ch <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() { <-ch })
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// TempFile creates a spooled temp file.
func TempFile(pattern string) (*os.File, error) {
	d := currentDir()
	_ = os.MkdirAll(d, 0o700)

	return os.CreateTemp(d, pattern)
}

// Download streams src to a spooled temp file and rewinds it for
// reading. When maxBytes > 0, payloads larger than maxBytes fail with
// ErrTooLarge and leave no file behind.
func Download(pattern string, src io.Reader, maxBytes int64) (*os.File, error) {
	tmp, err := TempFile(pattern)
	if err != nil {
		return nil, err
	}

	reader := src
	if maxBytes > 0 {
		reader = io.LimitReader(src, maxBytes+1)
	}

	written, err := io.Copy(tmp, reader)
	if err != nil {
		tmp.Close()
		Remove(tmp.Name())
		return nil, err
	}

	if maxBytes > 0 && written > maxBytes {
		tmp.Close()
		Remove(tmp.Name())
		return nil, ErrTooLarge
	}

	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		tmp.Close()
		Remove(tmp.Name())
		return nil, err
	}

	return tmp, nil
}

// Remove deletes path. It is a no-op for paths outside the spool directory.
func Remove(path string) {
	if filepath.Dir(path) != currentDir() {
		return
	}

	_ = os.Remove(path)
}

// RemoveFiles closes and deletes the spooled files backing the given
// discord files. Files that were not spooled are left alone.
func RemoveFiles(files []*discord.File) {
	d := currentDir()

	for _, file := range files {
		if file == nil {
			continue
		}

		spooled, ok := file.Reader.(*os.File)
		if !ok {
			continue
		}

		if filepath.Dir(spooled.Name()) != d {
			continue
		}

		spooled.Close()
		_ = os.Remove(spooled.Name())
	}
}

// Sweep deletes leftover spool files from previous runs.
func Sweep() {
	d := currentDir()

	entries, err := os.ReadDir(d)
	if err != nil {
		return
	}

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), filePrefix) {
			continue
		}

		_ = os.Remove(filepath.Join(d, entry.Name()))
	}
}
