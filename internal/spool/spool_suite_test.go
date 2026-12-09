package spool

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestSpool(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Spool Suite")
}

var _ = Describe("Temp files", func() {
	It("creates files inside the configured directory", func() {
		dir := GinkgoT().TempDir()
		Configure(Config{Dir: dir})
		DeferCleanup(func() { Configure(DefaultConfig()) })

		file, err := TempFile("bt-video-*.mp4")

		Expect(err).NotTo(HaveOccurred())
		Expect(filepath.Dir(file.Name())).To(Equal(dir))

		file.Close()
		Remove(file.Name())

		Expect(file.Name()).NotTo(BeAnExistingFile())
	})

	It("ignores paths outside the spool directory", func() {
		dir := GinkgoT().TempDir()
		Configure(Config{Dir: dir})
		DeferCleanup(func() { Configure(DefaultConfig()) })

		outside := filepath.Join(GinkgoT().TempDir(), "outside.mp4")
		Expect(os.WriteFile(outside, []byte("data"), 0o600)).To(Succeed())

		Remove(outside)

		Expect(outside).To(BeAnExistingFile())
	})
})

var _ = Describe("RemoveFiles", func() {
	It("closes and deletes spooled files, leaving others alone", func() {
		dir := GinkgoT().TempDir()
		Configure(Config{Dir: dir})
		DeferCleanup(func() { Configure(DefaultConfig()) })

		spooled, err := TempFile("bt-video-*.mp4")
		Expect(err).NotTo(HaveOccurred())

		plain := filepath.Join(GinkgoT().TempDir(), "plain.mp4")
		Expect(os.WriteFile(plain, []byte("data"), 0o600)).To(Succeed())

		disk, err := os.Open(plain)
		Expect(err).NotTo(HaveOccurred())

		RemoveFiles([]*discord.File{
			{Reader: spooled},
			{Reader: disk},
			nil,
		})

		Expect(spooled.Name()).NotTo(BeAnExistingFile())
		Expect(plain).To(BeAnExistingFile())

		// Non-spooled handles must stay open for their caller.
		_, statErr := disk.Stat()
		Expect(statErr).NotTo(HaveOccurred())
		Expect(disk.Close()).To(Succeed())
	})
})

var _ = Describe("Sweep", func() {
	It("deletes leftover spool files and leaves unrelated files alone", func() {
		dir := GinkgoT().TempDir()
		Configure(Config{Dir: dir})
		DeferCleanup(func() { Configure(DefaultConfig()) })

		stale := filepath.Join(dir, "bt-video-stale.mp4")
		unrelated := filepath.Join(dir, "keep.txt")
		Expect(os.WriteFile(stale, []byte("data"), 0o600)).To(Succeed())
		Expect(os.WriteFile(unrelated, []byte("keep"), 0o600)).To(Succeed())

		Sweep()

		Expect(stale).NotTo(BeAnExistingFile())
		Expect(unrelated).To(BeAnExistingFile())
	})
})

var _ = Describe("Download", func() {
	dir := ""
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		Configure(Config{Dir: dir})
		DeferCleanup(func() { Configure(DefaultConfig()) })
	})

	It("streams content to a rewound file", func() {
		file, err := Download("bt-video-*.mp4", strings.NewReader("data"), 16)

		Expect(err).NotTo(HaveOccurred())

		content, err := os.ReadFile(file.Name())

		Expect(err).NotTo(HaveOccurred())
		Expect(string(content)).To(Equal("data"))

		file.Close()
		Remove(file.Name())

		Expect(file.Name()).NotTo(BeAnExistingFile())
	})

	It("rejects payloads exceeding maxBytes and removes the temp file", func() {
		_, err := Download("bt-video-*.mp4", strings.NewReader("123456"), 5)

		Expect(err).To(MatchError(ErrTooLarge))

		entries, err := os.ReadDir(dir)
		Expect(err).NotTo(HaveOccurred())
		Expect(entries).To(BeEmpty())
	})

	It("leaves no file behind when streaming fails", func() {
		_, err := Download("bt-video-*.mp4", &failingReader{}, 16)

		Expect(err).To(HaveOccurred())

		entries, err := os.ReadDir(dir)

		Expect(err).NotTo(HaveOccurred())
		Expect(entries).To(BeEmpty())
	})
})

var _ = Describe("Acquire", func() {
	It("unblocks when ctx is cancelled while all slots are full", func() {
		dir := GinkgoT().TempDir()
		Configure(Config{MaxConcurrent: 1, Dir: dir})
		DeferCleanup(func() { Configure(DefaultConfig()) })

		release, err := Acquire(context.Background())
		Expect(err).NotTo(HaveOccurred())
		defer release()

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()

		_, err = Acquire(ctx)
		Expect(err).To(MatchError(context.DeadlineExceeded))
	})

	It("releases the original slot channel even after Configure swaps slots", func() {
		dir := GinkgoT().TempDir()
		Configure(Config{MaxConcurrent: 1, Dir: dir})
		DeferCleanup(func() { Configure(DefaultConfig()) })

		release, err := Acquire(context.Background())
		Expect(err).NotTo(HaveOccurred())

		Configure(Config{MaxConcurrent: 1, Dir: dir})

		// Must not block on the newly created empty channel.
		release()
	})
})

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("boom")
}

var _ = Describe("Configure", func() {
	It("fills zero values with defaults", func() {
		cfg := Configure(Config{})

		Expect(cfg).To(Equal(DefaultConfig()))

		Configure(DefaultConfig())
	})

	It("cleans trailing slashes in Dir so Remove works", func() {
		dir := GinkgoT().TempDir()
		cfg := Configure(Config{Dir: dir + string(os.PathSeparator)})
		DeferCleanup(func() { Configure(DefaultConfig()) })

		Expect(cfg.Dir).To(Equal(dir))

		file, err := TempFile("bt-video-*.mp4")
		Expect(err).NotTo(HaveOccurred())

		file.Close()
		Remove(file.Name())

		Expect(file.Name()).NotTo(BeAnExistingFile())
	})

	It("keeps explicit values", func() {
		dir := GinkgoT().TempDir()
		cfg := Configure(Config{
			MaxConcurrent: 2,
			Dir:           dir,
		})

		Expect(cfg.MaxConcurrent).To(Equal(2))
		Expect(cfg.Dir).To(Equal(dir))

		Configure(DefaultConfig())
	})
})
