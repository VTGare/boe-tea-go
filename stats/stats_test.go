package stats

import (
	"context"
	"sync"
	"testing"

	"github.com/VTGare/boe-tea-go/artworks"
	"github.com/VTGare/gumi/v2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestStats(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Stats Suite")
}

type fakeProvider struct {
	info artworks.Info
}

func (f fakeProvider) Info() artworks.Info {
	return f.info
}

func (fakeProvider) Match(_ string) (string, bool) {
	return "", false
}

func (fakeProvider) Find(_ context.Context, _ string) (artworks.Artwork, error) {
	return nil, nil
}

var _ = Describe("Stats", func() {
	It("seeds commands and providers using provider Info labels", func() {
		r := gumi.New(gumi.Config{})
		r.Register(&gumi.Command{
			Name:        "ping",
			Description: "ping",
			Handler:     func(_ *gumi.Context) error { return nil },
		})
		r.Register(&gumi.Command{
			Name:        "set",
			Description: "set",
			Subcommands: []*gumi.Command{
				{Name: "prefix", Description: "prefix", Handler: func(_ *gumi.Context) error { return nil }},
			},
		})

		s := New(r, []artworks.Provider{
			fakeProvider{info: artworks.Info{Key: "twitter", Label: "Twitter"}},
			fakeProvider{info: artworks.Info{Key: "pixiv"}},
			fakeProvider{info: artworks.Info{}},
			nil,
		})

		cmdItems, cmdTotal := s.CommandStats()
		Expect(cmdTotal).To(Equal(int64(0)))
		Expect(cmdItems).To(Equal([]Item{
			{Name: "ping", Count: 0},
			{Name: "set prefix", Count: 0},
		}))

		artItems, artTotal := s.ArtworkStats()
		Expect(artTotal).To(Equal(int64(0)))
		Expect(artItems).To(Equal([]Item{
			{Name: "Twitter", Count: 0},
			{Name: "pixiv", Count: 0},
			{Name: "unknown", Count: 0},
		}))
	})

	It("sorts by count descending and breaks ties alphabetically", func() {
		s := New(gumi.New(gumi.Config{}), nil)

		s.IncrementCommand("zebra")
		s.IncrementCommand("alpha")
		s.IncrementCommand("middle")
		s.IncrementCommand("middle")

		items, total := s.CommandStats()
		Expect(total).To(Equal(int64(4)))
		Expect(items).To(Equal([]Item{
			{Name: "middle", Count: 2},
			{Name: "alpha", Count: 1},
			{Name: "zebra", Count: 1},
		}))
	})

	It("handles concurrent increments and reads without races", func() {
		tw := fakeProvider{info: artworks.Info{Key: "twitter", Label: "Twitter"}}
		px := fakeProvider{info: artworks.Info{Key: "pixiv", Label: "Pixiv"}}
		s := New(gumi.New(gumi.Config{}), []artworks.Provider{tw})

		const workers = 16
		const iters = 50

		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for range iters {
					s.IncrementCommand("ping")
					s.IncrementCommand("stats")
					s.IncrementArtwork(tw)
					s.IncrementArtwork(px)
					s.IncrementArtwork(nil)
					_, _ = s.CommandStats()
					_, _ = s.ArtworkStats()
				}
			}()
		}
		wg.Wait()

		const expected = int64(workers * iters)

		cmdItems, cmdTotal := s.CommandStats()
		Expect(cmdTotal).To(Equal(expected * 2))
		Expect(cmdItems).To(Equal([]Item{
			{Name: "ping", Count: expected},
			{Name: "stats", Count: expected},
		}))

		artItems, artTotal := s.ArtworkStats()
		Expect(artTotal).To(Equal(expected * 3))
		Expect(artItems).To(Equal([]Item{
			{Name: "Pixiv", Count: expected},
			{Name: "Twitter", Count: expected},
			{Name: "unknown", Count: expected},
		}))
	})
})
